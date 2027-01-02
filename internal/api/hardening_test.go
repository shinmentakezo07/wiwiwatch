package api

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"aniwatchproxy/internal/cache"
	"aniwatchproxy/internal/provider"
)

type ctxProvider struct {
	*fakeProvider
}

func (p *ctxProvider) Search(ctx context.Context, _ string, _ url.Values) (provider.SearchPage, error) {
	<-ctx.Done()
	return provider.SearchPage{}, ctx.Err()
}

func (p *ctxProvider) Catalog(ctx context.Context, _ string, _ url.Values) (provider.SearchPage, error) {
	<-ctx.Done()
	return provider.SearchPage{}, ctx.Err()
}

func (p *ctxProvider) Episodes(ctx context.Context, _ string, _ url.Values) ([]provider.Episode, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

func (p *ctxProvider) Servers(ctx context.Context, _ string, _ url.Values) ([]provider.Server, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

func (p *ctxProvider) Stream(ctx context.Context, _ string, _ url.Values) provider.Source {
	<-ctx.Done()
	return provider.Source{Type: "error", Error: ctx.Err().Error()}
}

func TestHLSBlockedIP(t *testing.T) {
	blocked := []string{
		"127.0.0.1", "10.1.2.3", "172.16.0.1", "192.168.1.1", "169.254.169.254",
		"0.0.0.0", "0.1.2.3", "100.64.0.1", "192.0.2.1", "198.18.0.1", "240.0.0.1",
		"::1", "fc00::1", "fe80::1", "::", "::ffff:127.0.0.1", "64:ff9b::7f00:1",
		"2002:7f00:1::1", "2001:db8::1",
	}
	for _, s := range blocked {
		if ip := net.ParseIP(s); !hlsBlockedIP(ip) {
			t.Errorf("hlsBlockedIP(%s) = false, want true", s)
		}
	}
	allowed := []string{"8.8.8.8", "93.184.216.34", "2606:4700:4700::1111", "::ffff:8.8.8.8"}
	for _, s := range allowed {
		if ip := net.ParseIP(s); hlsBlockedIP(ip) {
			t.Errorf("hlsBlockedIP(%s) = true, want false", s)
		}
	}
}

func TestHLSSSRFBlocksPrivateAddresses(t *testing.T) {
	t.Setenv("HLS_ALLOWED_HOSTS", "")
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "secret-upstream-body")
	}))
	defer up.Close()
	_, port, err := net.SplitHostPort(strings.TrimPrefix(up.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	h := newTestHandler()
	for _, target := range []string{
		up.URL + "/api/providers",
		"http://localhost:" + port + "/",
		"http://169.254.169.254/latest/meta-data/",
		"http://10.0.0.1/",
		"http://[::1]/",
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/hls?url="+url.QueryEscape(target), nil))
		if rec.Code != http.StatusForbidden {
			t.Errorf("%s status=%d, want 403 (body=%s)", target, rec.Code, rec.Body.String())
		}
		if strings.Contains(rec.Body.String(), "secret-upstream-body") {
			t.Errorf("%s leaked upstream body", target)
		}
	}
}

func TestHLSResolveHostExplicitAllowlist(t *testing.T) {
	s := &server{}
	if _, err := s.hlsResolveHost(context.Background(), "127.0.0.1"); err == nil {
		t.Error("loopback should be blocked by default")
	}
	s.hlsAllowed = []string{"127.0.0.1"}
	if ips, err := s.hlsResolveHost(context.Background(), "127.0.0.1"); err != nil || len(ips) != 1 {
		t.Errorf("explicitly allowed host = %v, %v", ips, err)
	}
}

func TestHLSRedirectToPrivateBlocked(t *testing.T) {
	s := &server{}
	client := s.hlsHTTPClient()
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:1234/seg.ts", nil)
	if err := client.CheckRedirect(req, nil); err == nil {
		t.Error("redirect to loopback should be rejected")
	}
	req = httptest.NewRequest(http.MethodGet, "http://8.8.8.8/seg.ts", nil)
	if err := client.CheckRedirect(req, nil); err != nil {
		t.Errorf("redirect to public IP rejected: %v", err)
	}
}

func TestHLSDetectsRedirectedPlaylistAndRejectsOversize(t *testing.T) {
	t.Setenv("HLS_ALLOWED_HOSTS", "127.0.0.1")
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/start":
			http.Redirect(w, r, "/final.m3u8", http.StatusFound)
		case "/final.m3u8":
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = io.WriteString(w, "#EXTM3U\n#EXTINF:4,\nseg.ts\n")
		case "/huge.m3u8":
			w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
			_, _ = io.WriteString(w, "#EXTM3U\n#"+strings.Repeat("a", 5<<20)+"\n")
		default:
			http.NotFound(w, r)
		}
	}))
	defer up.Close()
	h := newTestHandler()

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/hls?url="+url.QueryEscape(up.URL+"/start"), nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("redirected playlist status=%d body=%s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if !strings.Contains(body, "/api/hls?url="+url.QueryEscape(up.URL+"/seg.ts")) {
		t.Errorf("redirected playlist not rewritten:\n%s", body)
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/hls?url="+url.QueryEscape(up.URL+"/huge.m3u8"), nil))
	if rec.Code != http.StatusBadGateway || !strings.Contains(rec.Body.String(), "size cap") {
		t.Errorf("oversize playlist status=%d body=%s, want 502 size cap", rec.Code, rec.Body.String())
	}
}

func TestClientIPIgnoresXFFFromPublicPeer(t *testing.T) {
	t.Setenv("HLS_TRUST_PROXY", "1")
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.RemoteAddr = "198.51.100.10:5555"
	r.Header.Set("X-Forwarded-For", "203.0.113.7")
	if got := clientIP(r); got != "198.51.100.10" {
		t.Errorf("public peer XFF trusted: got %q, want socket peer", got)
	}
	r.RemoteAddr = "[::1]:5555"
	if got := clientIP(r); got != "203.0.113.7" {
		t.Errorf("loopback peer XFF not trusted: got %q", got)
	}
}

func TestHLSClientRPSRejectsNonFinite(t *testing.T) {
	for _, v := range []string{"Inf", "+Inf", "-Inf", "NaN", "0", "-5", "bogus"} {
		t.Setenv("HLS_CLIENT_RPS", v)
		if got := hlsClientRPS(); got != defaultHLSClientRPS {
			t.Errorf("HLS_CLIENT_RPS=%q -> %v, want default %d", v, got, defaultHLSClientRPS)
		}
	}
	t.Setenv("HLS_CLIENT_RPS", "5")
	if got := hlsClientRPS(); got != 5 {
		t.Errorf("HLS_CLIENT_RPS=5 -> %v, want 5", got)
	}
}

func TestCacheKeysNormalized(t *testing.T) {
	f := &fakeProvider{
		name: "fake",
		page: provider.SearchPage{Results: []provider.SearchResult{{ID: "1", Title: "Naruto"}}, Page: 1},
		eps:  []provider.Episode{{Number: 1, ID: "1", Title: "Ep"}},
	}
	s := &server{
		providers:    map[string]provider.Provider{"fake": f},
		searchCache:  cache.New[provider.SearchPage](500, searchCacheTTL),
		episodeCache: cache.New[[]provider.Episode](500, episodeCacheTTL),
	}
	for _, opts := range []url.Values{
		{"page": {"1"}, "per_page": {"1000001"}, "x": {"1"}},
		{"page": {"1"}, "per_page": {"1000002"}, "x": {"2"}, "title": {"junk"}},
	} {
		if _, err := s.cachedSearch(context.Background(), "fake", f, "naruto", opts); err != nil {
			t.Fatal(err)
		}
	}
	if n := atomic.LoadInt32(&f.calls); n != 1 {
		t.Errorf("search calls = %d, want 1 (unknown params must not fragment cache)", n)
	}
	for _, opts := range []url.Values{
		{"page": {"1"}, "per_page": {"1000001"}, "x": {"1"}},
		{"page": {"1"}, "per_page": {"1000002"}, "y": {"2"}},
	} {
		if _, err := s.cachedCatalog(context.Background(), "fake", f, "trending", opts); err != nil {
			t.Fatal(err)
		}
	}
	if n := atomic.LoadInt32(&f.calls); n != 2 {
		t.Errorf("catalog calls = %d, want 2 (one search + one catalog)", n)
	}
	for _, opts := range []url.Values{
		{"title": {"a"}, "x": {"1"}},
		{"title": {"b"}, "y": {"2"}},
	} {
		if _, err := s.cachedEpisodes(context.Background(), "fake", f, "9", opts); err != nil {
			t.Fatal(err)
		}
	}
	if n := atomic.LoadInt32(&f.epsCalls); n != 1 {
		t.Errorf("episode calls = %d, want 1 (title/unknown params must not fragment cache)", n)
	}
	if _, err := s.cachedEpisodes(context.Background(), "fake", f, "9", url.Values{"slug": {"other"}}); err != nil {
		t.Fatal(err)
	}
	if n := atomic.LoadInt32(&f.epsCalls); n != 2 {
		t.Errorf("episode calls after slug change = %d, want 2", n)
	}
}

func TestPerProviderHandlersHaveDeadline(t *testing.T) {
	old := providerRequestTimeout
	providerRequestTimeout = 30 * time.Millisecond
	defer func() { providerRequestTimeout = old }()

	s := &server{providers: map[string]provider.Provider{"slow": &ctxProvider{&fakeProvider{name: "slow"}}}}
	cases := []struct {
		name     string
		path     string
		provider string
		id       string
		handler  func(http.ResponseWriter, *http.Request)
		status   int
	}{
		{"search", "/api/slow/search?q=x", "slow", "", s.handleSearch, http.StatusBadGateway},
		{"catalog", "/api/slow/catalog", "slow", "", s.handleProviderCatalog, http.StatusBadGateway},
		{"episodes", "/api/slow/episodes/1", "slow", "1", s.handleEpisodes, http.StatusBadGateway},
		{"servers", "/api/slow/servers/1", "slow", "1", s.handleServers, http.StatusBadGateway},
		{"stream", "/api/slow/stream?url=" + url.QueryEscape("https://example.com/a.m3u8"), "slow", "", s.handleStream, http.StatusOK},
	}
	for _, c := range cases {
		start := time.Now()
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, c.path, nil)
		req.SetPathValue("provider", c.provider)
		if c.id != "" {
			req.SetPathValue("id", c.id)
		}
		c.handler(rec, req)
		if elapsed := time.Since(start); elapsed > time.Second {
			t.Errorf("%s blocked for %v past its deadline", c.name, elapsed)
		}
		if rec.Code != c.status {
			t.Errorf("%s status=%d, want %d (body=%s)", c.name, rec.Code, c.status, rec.Body.String())
		}
		if c.name == "stream" && !strings.Contains(rec.Body.String(), "deadline exceeded") {
			t.Errorf("stream body missing deadline error: %s", rec.Body.String())
		}
	}
}

func TestMatchExcludesPrefixOnly(t *testing.T) {
	stream := &fakeProvider{name: "aniyan", page: provider.SearchPage{
		Results: []provider.SearchResult{{ID: "seq", Title: "Naruto Shippuden"}},
	}}
	s := &server{providers: map[string]provider.Provider{"aniyan": stream}}
	match := func(title string) *unifiedResult {
		rec := httptest.NewRecorder()
		s.handleUnifiedMatch(rec, httptest.NewRequest(http.MethodGet, "/api/match?title="+url.QueryEscape(title), nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("match %q status=%d body=%s", title, rec.Code, rec.Body.String())
		}
		var got struct {
			Match *unifiedResult `json:"match"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		return got.Match
	}
	if m := match("Naruto"); m != nil {
		t.Errorf("prefix-only query resolved a sequel: %+v", m)
	}
	if m := match("Naruto Shippuden"); m == nil || m.Title != "Naruto Shippuden" {
		t.Errorf("strict match = %+v", m)
	}
}

func TestThumbnailsRequireStrictTitleMatch(t *testing.T) {
	al := &fakeProvider{
		name: "anilist",
		caps: []string{"search", "metadata"},
		page: provider.SearchPage{Results: []provider.SearchResult{{ID: "2", Title: "Naruto Shippuden"}}},
		eps:  []provider.Episode{{Number: 1, ID: "1", Title: "Ep 1", Image: "https://img/seq.jpg"}},
	}
	f := &fakeProvider{name: "fake", eps: []provider.Episode{{Number: 1, ID: "1:1", Title: "Ep 1"}}}
	s := &server{providers: map[string]provider.Provider{"fake": f, "anilist": al}}
	get := func(title string) []provider.Episode {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/api/fake/episodes/9?title="+url.QueryEscape(title), nil)
		req.SetPathValue("provider", "fake")
		req.SetPathValue("id", "9")
		s.handleEpisodes(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
		}
		var got struct {
			Episodes []provider.Episode `json:"episodes"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		return got.Episodes
	}
	if eps := get("Naruto"); len(eps) != 1 || eps[0].Image != "" {
		t.Errorf("sequel thumbnails attached to prefix-only match: %+v", eps)
	}
	if eps := get("Naruto Shippuden"); len(eps) != 1 || eps[0].Image != "https://img/seq.jpg" {
		t.Errorf("strict-match thumbnails missing: %+v", eps)
	}
}

func TestWithRecoverAfterHeadersSent(t *testing.T) {
	oldOut := log.Writer()
	log.SetOutput(io.Discard)
	defer log.SetOutput(oldOut)

	h := withRecover(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/after" {
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, "partial")
			panic("late boom")
		}
		panic("early boom")
	}))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/before", nil))
	if rec.Code != http.StatusInternalServerError || !strings.Contains(rec.Body.String(), "internal server error") {
		t.Errorf("early panic status=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/after", nil))
	if rec.Code != http.StatusOK {
		t.Errorf("late panic status=%d, want 200", rec.Code)
	}
	if body := rec.Body.String(); body != "partial" {
		t.Errorf("late panic body=%q, want %q", body, "partial")
	}
}

func TestIndexHardening(t *testing.T) {
	h := newTestHandler()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/assets", nil))
	if rec.Code != http.StatusNotFound {
		t.Errorf("/assets status=%d, want 404", rec.Code)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/index.html", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `id="root"`) {
		t.Fatalf("/index.html status=%d", rec.Code)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-cache" {
		t.Errorf("/index.html Cache-Control=%q, want no-cache", cc)
	}
	if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Errorf("X-Content-Type-Options=%q, want nosniff", got)
	}
	if rec.Header().Get("Content-Security-Policy") == "" {
		t.Error("missing Content-Security-Policy header")
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/providers", nil))
	if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Errorf("API X-Content-Type-Options=%q, want nosniff", got)
	}
}

func TestWarmCatalogsLoopStopsOnCancel(t *testing.T) {
	f := &fakeProvider{name: "fake", page: provider.SearchPage{Results: []provider.SearchResult{{ID: "1", Title: "A"}}}}
	s := &server{
		providers:   map[string]provider.Provider{"fake": f},
		searchCache: cache.New[provider.SearchPage](500, searchCacheTTL),
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	s.warmCatalogsLoop(ctx)
	if n := atomic.LoadInt32(&f.calls); n != 0 {
		t.Errorf("warmup ran after context cancel: %d calls", n)
	}
}
