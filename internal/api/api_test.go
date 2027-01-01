package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"aniwatchproxy/internal/provider"
)

type fakeProvider struct {
	name  string
	page  provider.SearchPage
	err   error
	calls int32
}

func (f *fakeProvider) Info() provider.Info {
	return provider.Info{Name: f.name, Capabilities: []string{"search"}}
}

func (f *fakeProvider) Search(context.Context, string, url.Values) (provider.SearchPage, error) {
	atomic.AddInt32(&f.calls, 1)
	return f.page, f.err
}

func (f *fakeProvider) Catalog(context.Context, string, url.Values) (provider.SearchPage, error) {
	atomic.AddInt32(&f.calls, 1)
	return f.page, f.err
}

func (f *fakeProvider) Episodes(context.Context, string, url.Values) ([]provider.Episode, error) {
	return nil, nil
}

func (f *fakeProvider) Servers(context.Context, string, url.Values) ([]provider.Server, error) {
	return nil, nil
}

func (f *fakeProvider) Stream(context.Context, string, url.Values) provider.Source {
	return provider.Source{Type: "embed"}
}

func TestHLSProxyRewritesPlaylistAndStreamsSegment(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/hls/index.m3u8":
			w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
			_, _ = io.WriteString(w, "#EXTM3U\n#EXTINF:4,\nseg0.ts\n#EXT-X-KEY:METHOD=AES-128,URI=\"key.bin\"\n")
		case "/hls/seg0.ts":
			if r.Header.Get("Range") != "bytes=0-1" {
				t.Errorf("Range not forwarded: %q", r.Header.Get("Range"))
			}
			w.Header().Set("Content-Type", "video/mp2t")
			w.WriteHeader(http.StatusPartialContent)
			_, _ = io.WriteString(w, "ts")
		default:
			http.NotFound(w, r)
		}
	}))
	defer up.Close()

	h := New()
	q := url.QueryEscape(up.URL + "/hls/index.m3u8")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/hls?url="+q, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("playlist status = %d, body=%s", rec.Code, rec.Body)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "#EXT-X-KEY:METHOD=AES-128,URI=\"/api/hls?url=") {
		t.Errorf("key URI not rewritten: %s", body)
	}
	if !strings.Contains(body, "\n/api/hls?url=") {
		t.Errorf("segment not rewritten: %s", body)
	}
	if strings.Contains(body, up.URL+"/hls/seg0.ts") {
		t.Errorf("segment left absolute: %s", body)
	}

	seg := url.QueryEscape(up.URL + "/hls/seg0.ts")
	req := httptest.NewRequest(http.MethodGet, "/api/hls?url="+seg, nil)
	req.Header.Set("Range", "bytes=0-1")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusPartialContent || rec.Body.String() != "ts" {
		t.Errorf("segment status=%d body=%q", rec.Code, rec.Body.String())
	}
}

func TestHLSProxyForwardsReferer(t *testing.T) {
	var gotReferer string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotReferer = r.Header.Get("Referer")
		w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
		_, _ = io.WriteString(w, "#EXTM3U\n#EXTINF:4,\nseg0.ts\n")
	}))
	defer up.Close()

	h := New()
	q := url.QueryEscape(up.URL + "/master.m3u8")
	ref := url.QueryEscape("https://megaplay.buzz/")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/hls?url="+q+"&ref="+ref, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	if gotReferer != "https://megaplay.buzz/" {
		t.Errorf("upstream Referer = %q, want https://megaplay.buzz/", gotReferer)
	}
	if !strings.Contains(rec.Body.String(), "&ref="+ref) {
		t.Errorf("rewritten segment lost ref: %s", rec.Body)
	}
}

func TestHLSAllowlist(t *testing.T) {
	t.Setenv("HLS_ALLOWED_HOSTS", "allowed.example, cdn.example")
	h := New()
	for _, path := range []string{
		"/api/hls?url=" + url.QueryEscape("https://evil.test/seg.ts"),
		"/api/hls?url=" + url.QueryEscape("https://notallowed.example/seg.ts"),
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusForbidden {
			t.Errorf("%s status = %d, want 403", path, rec.Code)
		}
	}
}

func TestUnifiedSearchGroupsAndErrors(t *testing.T) {
	a := &fakeProvider{name: "a", page: provider.SearchPage{
		Results: []provider.SearchResult{
			{ID: "1", Title: "Naruto", Image: "https://img/n.jpg", Format: "TV", Year: 2002, Episodes: 220},
			{ID: "2", Title: "Bleach", Format: "TV"},
		},
		Page: 1, HasMore: true,
	}}
	b := &fakeProvider{name: "b", page: provider.SearchPage{
		Results: []provider.SearchResult{
			{ID: "naruto-b", Title: "Naruto: Shippuden", Format: "TV"},
			{ID: "naruto-b2", Title: "NARUTO", Image: "https://img/b.jpg"},
		},
		Page: 1,
	}}
	bad := &fakeProvider{name: "bad", err: context.DeadlineExceeded}
	s := &server{
		providers:   map[string]provider.Provider{"a": a, "b": b, "bad": bad},
		searchCache: map[string]searchCacheEntry{},
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/search?q=naruto", nil)
	s.handleUnifiedSearch(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body)
	}
	var got struct {
		Results []unifiedResult   `json:"results"`
		HasMore bool              `json:"hasMore"`
		Errors  map[string]string `json:"errors"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	// "Naruto" from a and "NARUTO" from b merge into one group.
	if len(got.Results) != 3 {
		t.Fatalf("want 3 groups, got %d: %+v", len(got.Results), got.Results)
	}
	naruto := got.Results[0]
	if naruto.Title != "Naruto" || len(naruto.Providers) != 2 {
		t.Errorf("first group = %+v", naruto)
	}
	if naruto.Providers["a"].ID != "1" || naruto.Providers["b"].ID != "naruto-b2" {
		t.Errorf("providers = %+v", naruto.Providers)
	}
	if naruto.Image != "https://img/n.jpg" || naruto.Episodes != 220 || naruto.Year != 2002 {
		t.Errorf("merged metadata = %+v", naruto)
	}
	if !got.HasMore {
		t.Error("hasMore should be true")
	}
	if _, ok := got.Errors["bad"]; !ok || len(got.Errors) != 1 {
		t.Errorf("errors = %+v", got.Errors)
	}

	// The provider filter limits which providers are queried.
	rec = httptest.NewRecorder()
	s.handleUnifiedSearch(rec, httptest.NewRequest(http.MethodGet, "/api/search?q=naruto&providers=b", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("filtered status = %d", rec.Code)
	}
	var got2 struct {
		Results []unifiedResult   `json:"results"`
		HasMore bool              `json:"hasMore"`
		Errors  map[string]string `json:"errors"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got2); err != nil {
		t.Fatal(err)
	}
	if len(got2.Results) != 2 || len(got2.Results[0].Providers) != 1 || got2.Results[0].Providers["b"].ID != "naruto-b2" {
		t.Errorf("filtered results = %+v", got2.Results)
	}
	if len(got2.Errors) != 0 {
		t.Errorf("filtered errors = %+v", got2.Errors)
	}
}

func TestSearchCache(t *testing.T) {
	f := &fakeProvider{name: "fake", page: provider.SearchPage{Results: []provider.SearchResult{{ID: "1", Title: "Naruto"}}, Page: 1}}
	s := &server{providers: map[string]provider.Provider{"fake": f}, searchCache: map[string]searchCacheEntry{}}
	q := url.Values{"q": {"Naruto"}, "page": {"1"}}
	for i := 0; i < 3; i++ {
		pg, err := s.cachedSearch(context.Background(), "fake", f, "naruto", q)
		if err != nil || len(pg.Results) != 1 {
			t.Fatalf("cachedSearch = %+v, %v", pg, err)
		}
	}
	if n := atomic.LoadInt32(&f.calls); n != 1 {
		t.Errorf("upstream called %d times, want 1", n)
	}
	// Different page is a different cache key.
	_, _ = s.cachedSearch(context.Background(), "fake", f, "naruto", url.Values{"q": {"naruto"}, "page": {"2"}})
	if n := atomic.LoadInt32(&f.calls); n != 2 {
		t.Errorf("upstream called %d times after page change, want 2", n)
	}
	// Errors are not cached.
	bad := &fakeProvider{name: "bad", err: context.DeadlineExceeded}
	for i := 0; i < 2; i++ {
		_, _ = s.cachedSearch(context.Background(), "bad", bad, "x", url.Values{})
	}
	if n := atomic.LoadInt32(&bad.calls); n != 2 {
		t.Errorf("error result was cached, calls=%d", n)
	}
}

func TestBadURLsRejected(t *testing.T) {
	h := New()
	for _, path := range []string{"/api/hls?url=javascript:alert(1)", "/api/aniwatch/stream?url=ftp://x", "/api/aniwatch/episodes/abc", "/api/aniwatch/servers/1;2", "/api/aniyan/search", "/api/reanime/search?q=", "/api/search"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s status = %d, want 400", path, rec.Code)
		}
	}
}

func TestIndexServed(t *testing.T) {
	rec := httptest.NewRecorder()
	New().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "providerSel") {
		t.Errorf("index status=%d", rec.Code)
	}
}

func TestProvidersEndpointAndRouting(t *testing.T) {
	h := New()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/providers", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("providers status = %d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{`"name":"aniwatch"`, `"name":"aniyan"`, `"name":"miruro"`, `"name":"reanime"`} {
		if !strings.Contains(body, want) {
			t.Errorf("providers missing %s: %s", want, body)
		}
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/nope/episodes/1", nil))
	if rec.Code != http.StatusNotFound {
		t.Errorf("unknown provider status = %d, want 404", rec.Code)
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/miruro/servers/not-an-episode-id", nil))
	if rec.Code != http.StatusBadGateway {
		t.Errorf("miruro bad episode id status = %d, want 502", rec.Code)
	}
}

func TestMiruroStreamDirectWithHeaders(t *testing.T) {
	h := New()
	q := url.Values{
		"url":     {"https://violet12.example/m/KEY/master.m3u8"},
		"referer": {"https://ultracloud.cc/"},
		"origin":  {"https://ultracloud.cc"},
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/miruro/stream?"+q.Encode(), nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body)
	}
	var got struct {
		Provider string            `json:"provider"`
		Source   string            `json:"source"`
		Type     string            `json:"type"`
		Headers  map[string]string `json:"headers"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Provider != "miruro" || got.Type != "hls" || got.Source != q.Get("url") {
		t.Errorf("got %+v", got)
	}
	if got.Headers["Referer"] != "https://ultracloud.cc/" || got.Headers["Origin"] != "https://ultracloud.cc" {
		t.Errorf("headers = %+v", got.Headers)
	}
}
