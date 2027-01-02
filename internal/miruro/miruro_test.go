package miruro

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"aniwatchproxy/internal/anilist"
	"aniwatchproxy/internal/cache"
	"aniwatchproxy/internal/provider"
	"aniwatchproxy/internal/titlematch"
)

type fakeFB struct {
	search     []provider.SearchResult
	searchFunc func(query string) []provider.SearchResult
	eps        map[string][]provider.Episode
	servers    map[string][]provider.Server
}

func (f fakeFB) Search(_ context.Context, query string, _ url.Values) (provider.SearchPage, error) {
	if f.searchFunc != nil {
		return provider.SearchPage{Results: f.searchFunc(query), Page: 1}, nil
	}
	return provider.SearchPage{Results: f.search, Page: 1}, nil
}

func (f fakeFB) Episodes(_ context.Context, id string, _ url.Values) ([]provider.Episode, error) {
	return f.eps[id], nil
}

func (f fakeFB) Servers(_ context.Context, id string, _ url.Values) ([]provider.Server, error) {
	return f.servers[id], nil
}

func encodeCatalogForTest(t *testing.T, plain string) []byte {
	t.Helper()
	var gz bytes.Buffer
	zw := gzip.NewWriter(&gz)
	if _, err := zw.Write([]byte(plain)); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	out := make([]byte, gz.Len())
	for i, b := range gz.Bytes() {
		out[i] = b ^ catalogKey[i%len(catalogKey)]
	}
	return out
}

func TestDecodeCatalog(t *testing.T) {
	plain := `{"data":[{"id":"abc"}]}`
	got, err := decodeCatalog(encodeCatalogForTest(t, plain))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != plain {
		t.Errorf("decoded = %q, want %q", got, plain)
	}
	// Plain JSON passes through untouched.
	if got, err := decodeCatalog([]byte(` {"tracks":[]}`)); err != nil || string(got) != `{"tracks":[]}` {
		t.Errorf("plain json: %q, %v", got, err)
	}
}

func TestSplitEpisodeID(t *testing.T) {
	id, n, ok := splitEpisodeID("efSlEo_h28_Wlc-0nfb6WAmx2ecK7AD7:12")
	if !ok || id != "efSlEo_h28_Wlc-0nfb6WAmx2ecK7AD7" || n != "12" {
		t.Errorf("got %q %q %v", id, n, ok)
	}
	for _, bad := range []string{"", ":1", "abc:", "abc"} {
		if _, _, ok := splitEpisodeID(bad); ok {
			t.Errorf("splitEpisodeID(%q) should fail", bad)
		}
	}
}

func TestParsePlay(t *testing.T) {
	body := []byte(`{"tracks":[
	  {"track":"ssub","providers":[{"provider":"sun","servers":[
	    {"server":"icarus-2-1","headers":{"Origin":"https://ultracloud.cc","Referer":"https://ultracloud.cc/"},"streams":[{"url":"https://violet12.example/m/KEY/master.m3u8","format":"hls"}]},
	    {"server":"empty","headers":{},"streams":[]}
	  ]}]},
	  {"track":"dub","providers":[{"provider":"kiwi","servers":[
	    {"server":"kwik","embed":{"url":"https://embed.example/e/1"},"streams":[]}
	  ]}]}
	]}`)
	servers, err := parsePlay(body)
	if err != nil {
		t.Fatal(err)
	}
	if len(servers) != 2 {
		t.Fatalf("want 2 servers, got %d: %+v", len(servers), servers)
	}
	sub := servers[0]
	if sub.Type != "sub" || sub.Track != "ssub" || sub.URL != "https://violet12.example/m/KEY/master.m3u8" {
		t.Errorf("sub = %+v", sub)
	}
	if sub.Headers["Referer"] != "https://ultracloud.cc/" || sub.Headers["Origin"] != "https://ultracloud.cc" {
		t.Errorf("sub headers = %+v", sub.Headers)
	}
	dub := servers[1]
	if dub.Type != "dub" || dub.URL != "https://embed.example/e/1" {
		t.Errorf("dub = %+v", dub)
	}
	if _, err := parsePlay([]byte(`{"tracks":[]}`)); err == nil {
		t.Error("want error for empty tracks")
	}
}

func TestParseSvelteEpisodes(t *testing.T) {
	lines := []string{
		`{"type":"data","nodes":[{"type":"skip"},{"type":"data","data":[{"episodesData":1},["Promise",2],3]}]}`,
		`{"type":"chunk","id":3,"data":[{"episodes":1},[2,5],{"number":3,"title":4},1,"Episode 1",{"number":6,"title":7},2,"Episode 2"]}`,
	}
	eps, err := parseSvelteEpisodes([]byte(lines[0]+"\n"+lines[1]+"\n"), "abc")
	if err != nil {
		t.Fatal(err)
	}
	if len(eps) != 2 {
		t.Fatalf("want 2 episodes, got %d: %+v", len(eps), eps)
	}
	if eps[0].Number != 1 || eps[0].ID != "abc:1" || eps[0].Title != "Episode 1" {
		t.Errorf("eps[0] = %+v", eps[0])
	}
	if eps[1].Number != 2 || eps[1].ID != "abc:2" || eps[1].Title != "Episode 2" {
		t.Errorf("eps[1] = %+v", eps[1])
	}
	if _, err := parseSvelteEpisodes([]byte(`{"type":"data","nodes":[{"type":"data","data":[{}]}]}`), "abc"); err == nil {
		t.Error("want error when episodesData missing")
	}
}

func TestEpisodesCatalogAndAniListLookup(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/anime":
			if r.URL.Query().Get("anilist_id_in") != "216895" || r.URL.Query().Get("limit") != "100" {
				t.Errorf("unexpected lookup query: %s", r.URL.RawQuery)
			}
			_, _ = w.Write(encodeCatalogForTest(t, `{"data":[{"id":"abc"}]}`))
		case "/api/v1/anime/abc/episodes":
			_, _ = w.Write(encodeCatalogForTest(t, `{"data":[
			  {"episode_number":1,"title":"Episode 1","kind":"regular"},
			  {"episode_number":2,"title":"Episode 2"},
			  {"episode_number":20001,"title":"Magic Episode 1","kind":"special"}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	p := &Provider{C: &Client{Base: srv.URL, HTTP: srv.Client(), UserAgent: "test"}}
	eps, err := p.Episodes(context.Background(), "216895", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(eps) != 2 {
		t.Fatalf("want 2 regular episodes, got %d: %+v", len(eps), eps)
	}
	if eps[0].ID != "abc:1" || eps[1].ID != "abc:2" || eps[1].Title != "Episode 2" {
		t.Errorf("eps = %+v", eps)
	}
}

func TestServersPlayFallsBackToLegacy(t *testing.T) {
	var sawPlay, sawLegacy bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v1/anime/abc/episodes/8/play":
			sawPlay = true
			http.Error(w, "nope", http.StatusInternalServerError)
		case r.URL.Path == "/api/sources":
			sawLegacy = true
			if r.URL.Query().Get("id") != "abc" || r.URL.Query().Get("n") != "8" {
				t.Errorf("legacy query = %s", r.URL.RawQuery)
			}
			_, _ = w.Write([]byte(`{"tracks":[{"track":"sub","providers":[{"provider":"sun","servers":[{"server":"vault-6","headers":{"Referer":"https://ultracloud.cc/"},"streams":[{"url":"https://vault-6.example/m/K/index.m3u8","format":"hls"}]}]}]}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	p := &Provider{C: &Client{Base: srv.URL, HTTP: srv.Client(), UserAgent: "test"}}
	servers, err := p.Servers(context.Background(), "abc:8", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !sawPlay || !sawLegacy {
		t.Errorf("sawPlay=%v sawLegacy=%v", sawPlay, sawLegacy)
	}
	if len(servers) != 1 || servers[0].URL != "https://vault-6.example/m/K/index.m3u8" || servers[0].Type != "sub" {
		t.Errorf("servers = %+v", servers)
	}
}

func TestAniListFallbackUsesSharedClient(t *testing.T) {
	p := &Provider{}
	if got := p.anilistProvider().C; got != anilist.SharedClient() {
		t.Errorf("miruro AniList fallback client = %p, want shared client %p", got, anilist.SharedClient())
	}
}

func TestServersPreservesPlayDecodeError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/anime/abc/episodes/8/play":
			_, _ = w.Write([]byte("not-json-play-body"))
		case "/api/sources":
			http.Error(w, "legacy down", http.StatusInternalServerError)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	p := &Provider{C: &Client{Base: srv.URL, HTTP: srv.Client(), UserAgent: "test"}}
	_, err := p.Servers(context.Background(), "abc:8", nil)
	if err == nil {
		t.Fatal("want error when both play and legacy fail")
	}
	if !strings.Contains(err.Error(), "legacy fallback") || !strings.Contains(err.Error(), "play") {
		t.Errorf("error lost play decode/parse cause: %v", err)
	}
}

func TestCircuitBreakerHalfOpenSingleProbe(t *testing.T) {
	p := &Provider{C: &Client{Base: "http://127.0.0.1:1", HTTP: http.DefaultClient, UserAgent: "test"}}
	p.breakerMu.Lock()
	p.deadUntil = time.Now().Add(-time.Second)
	p.breakerMu.Unlock()
	if !p.originAlive() {
		t.Fatal("first caller after cooldown should probe")
	}
	if p.originAlive() {
		t.Fatal("concurrent caller should not probe while the first is in flight")
	}
	// Successful probe closes the breaker and reopens normal traffic.
	p.markResult(http.StatusOK)
	if !p.originAlive() || !p.originAlive() {
		t.Fatal("closed breaker should admit all callers")
	}
	// A failed probe re-opens the breaker immediately.
	p.breakerMu.Lock()
	p.deadUntil = time.Now().Add(-time.Second)
	p.consecutive403s = breakerThreshold - 1
	p.breakerMu.Unlock()
	if !p.originAlive() {
		t.Fatal("probe after cooldown not admitted")
	}
	p.markResult(http.StatusForbidden)
	if p.originAlive() {
		t.Fatal("failed probe should re-open breaker")
	}
}

func TestTitleScore(t *testing.T) {
	cases := []struct {
		a, b string
		ok   bool
	}{
		{"Naruto", "naruto", true},
		{"Naruto: Shippuden", "Naruto Shippuden", true},
		{"Naruto", "Naruto OVA9: Sunny Side Battle", false},
		{"Naruto", "Boruto: Naruto Next Generations", false},
		{"Black Clover", "Black Clover", true},
		{"Attack on Titan", "Attack on Titan Season 2", false},
	}
	for _, c := range cases {
		sc := titlematch.Score(c.a, c.b)
		if (sc >= 50) != c.ok {
			t.Errorf("Score(%q,%q) = %d, want match=%v", c.a, c.b, sc, c.ok)
		}
	}
	if titlematch.Score("Naruto", "Naruto") != 100 {
		t.Error("exact match should be 100")
	}
}

func TestAniListFallbackSearchAndEpisodes(t *testing.T) {
	blocked := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "<html>Attention Required! | Cloudflare</html>", http.StatusForbidden)
	}))
	defer blocked.Close()

	al := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Query     string         `json:"query"`
			Variables map[string]any `json:"variables"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("bad anilist request: %v", err)
			http.Error(w, "bad", 400)
			return
		}
		if strings.Contains(req.Query, "Page(page") {
			_, _ = io.WriteString(w, `{"data":{"Page":{"media":[{"id":20,"title":{"english":"Naruto","romaji":"NARUTO"},"coverImage":{"large":"https://img.example/n.jpg"},"format":"TV","seasonYear":2002,"episodes":3}]}}}`)
			return
		}
		if strings.Contains(req.Query, "Media(id") {
			_, _ = io.WriteString(w, `{"data":{"Media":{"id":20,"title":{"english":"Naruto","romaji":"NARUTO"},"coverImage":{"large":"https://img.example/n.jpg"},"format":"TV","seasonYear":2002,"episodes":3}}}`)
			return
		}
		http.Error(w, "unexpected query", 400)
	}))
	defer al.Close()

	p := &Provider{
		C:  &Client{Base: blocked.URL, HTTP: blocked.Client(), UserAgent: "test"},
		aw: fakeFB{},
		an: fakeFB{},
		al: &anilist.Provider{C: &anilist.Client{Base: al.URL, HTTP: al.Client()}},
	}

	// Search falls back to AniList when miruro returns 403.
	pg, err := p.Search(context.Background(), "naruto", nil)
	if err != nil {
		t.Fatal(err)
	}
	res := pg.Results
	if len(res) != 1 || res[0].ID != "20" || res[0].Title != "Naruto" || res[0].Episodes != 3 {
		t.Fatalf("search fallback = %+v", res)
	}

	// Episodes fall back to AniList metadata for numeric ids.
	eps, err := p.Episodes(context.Background(), "20", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(eps) != 3 || eps[0].ID != "20:1" || eps[2].Number != 3 {
		t.Fatalf("episodes fallback = %+v", eps)
	}

	// The title was remembered during search for the server fallback.
	if got := p.titleFor(context.Background(), "20"); got != "Naruto" {
		t.Errorf("titleFor = %q", got)
	}
}

func TestFallbackEnrichesEpisodesAndServers(t *testing.T) {
	blocked := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "<html>Attention Required! | Cloudflare</html>", http.StatusForbidden)
	}))
	defer blocked.Close()

	fb := fakeFB{
		search: []provider.SearchResult{
			{ID: "naruto-ova", Title: "Naruto OVA9: Sunny Side Battle", Episodes: 1},
			{ID: "naruto-eybxz", Title: "Naruto", Episodes: 3},
		},
		eps: map[string][]provider.Episode{
			"naruto-eybxz": {
				{Number: 1, ID: "16638", Title: "Enter: Naruto Uzumaki!"},
				{Number: 2, ID: "16639", Title: "My Name is Konohamaru!"},
				{Number: 3, ID: "16640", Title: "Sasuke and Sakura: Friends or Foes?"},
			},
		},
		servers: map[string][]provider.Server{
			"16638": {{Type: "sub", Name: "Vidstream-2", URL: "https://megaplay.buzz/stream/s-2/12352/sub"}},
		},
	}
	p := &Provider{
		C:      &Client{Base: blocked.URL, HTTP: blocked.Client(), UserAgent: "test"},
		titles: map[string]string{"20": "Naruto"},
		aw:     fakeFB{},
		an:     fb,
	}

	eps, err := p.Episodes(context.Background(), "20", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(eps) != 3 || eps[0].ID != "20:1" || eps[0].Title != "Enter: Naruto Uzumaki!" {
		t.Fatalf("enriched episodes = %+v", eps)
	}

	servers, err := p.Servers(context.Background(), "20:1", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(servers) != 1 || servers[0].Name != "aniyan · Vidstream-2" || servers[0].URL != "https://megaplay.buzz/stream/s-2/12352/sub" {
		t.Fatalf("fallback servers = %+v", servers)
	}
	// Second call is served from cache (fake still returns the same result).
	again, err := p.Servers(context.Background(), "20:1", nil)
	if err != nil || len(again) != 1 || again[0].Name != servers[0].Name {
		t.Fatalf("cached servers = %+v, %v", again, err)
	}
}

func TestPrefixFallbackForServers(t *testing.T) {
	blocked := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		w.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(w, "<!DOCTYPE html><html><title>Attention Required! | Cloudflare</title></html>")
	}))
	defer blocked.Close()

	fb := fakeFB{
		search: []provider.SearchResult{
			{ID: "doraemon-us", Title: "Doraemon (US)", Episodes: 52},
			{ID: "doraemon-2005", Title: "Doraemon (2005)", Episodes: 913},
		},
		eps: map[string][]provider.Episode{
			"doraemon-2005": {{Number: 1, ID: "x1", Title: "Episode 1"}},
			"doraemon-us":   {{Number: 1, ID: "u1", Title: "Episode 1"}},
		},
		servers: map[string][]provider.Server{
			"x1": {{Type: "sub", Name: "Vidstream-2", URL: "https://megaplay.buzz/stream/s-2/12352/sub"}},
			"u1": {{Type: "sub", Name: "US Server", URL: "https://megaplay.buzz/stream/s-2/999/sub"}},
		},
	}
	p := &Provider{
		C:      &Client{Base: blocked.URL, HTTP: blocked.Client(), UserAgent: "test"},
		titles: map[string]string{"501": "Doraemon"},
		aw:     fakeFB{},
		an:     fb,
	}
	servers, err := p.Servers(context.Background(), "501:1", nil)
	if err != nil {
		t.Fatal(err)
	}
	// The longer series wins within the prefix tier: Doraemon (2005), not (US).
	if len(servers) != 1 || servers[0].Name != "aniyan · Vidstream-2" || servers[0].URL != "https://megaplay.buzz/stream/s-2/12352/sub" {
		t.Fatalf("prefix fallback servers = %+v", servers)
	}

	// The 403 body is reported as a short Cloudflare message, not raw HTML.
	_, err = p.Servers(context.Background(), "999:1", nil)
	if err == nil || strings.Contains(err.Error(), "<html") || !strings.Contains(err.Error(), "Cloudflare") {
		t.Errorf("error should be sanitized, got: %v", err)
	}
}

func TestFallbackCache(t *testing.T) {
	p := &Provider{}
	if _, ok := p.cachedFallback("x:1"); ok {
		t.Error("empty cache should miss")
	}
	srv := []provider.Server{{Type: "sub", Name: "aniyan · HD", URL: "https://example/x"}}
	p.storeFallback("x:1", srv)
	got, ok := p.cachedFallback("x:1")
	if !ok || len(got) != 1 || got[0].URL != srv[0].URL {
		t.Errorf("cache hit = %+v, %v", got, ok)
	}
	// Returned slice is a copy.
	got[0].URL = "mutated"
	if again, _ := p.cachedFallback("x:1"); again[0].URL == "mutated" {
		t.Error("cache returned shared slice")
	}
}

func TestParseCatalogSearch(t *testing.T) {
	body := []byte(`{"data":[
	  {"id":"abc123","title":{"english":"Naruto","romaji":"NARUTO","native":"ナルト"},"cover_image":{"large":"https://img.example/n.jpg"},"format":"TV","status":"FINISHED","season_year":2002,"episode_counts":{"sub":220,"dub":220}},
	  {"id":"def456","title":"Bleach","cover_url":"https://img.example/b.jpg","format":"TV","year":2004,"episode_count":366},
	  {"id":"","title":"No ID"}],
	  "has_more":true,"next_cursor":"CUR1"}`)
	pg, err := parseCatalogSearch(body)
	if err != nil {
		t.Fatal(err)
	}
	res := pg.Results
	if len(res) != 2 {
		t.Fatalf("want 2 results, got %d: %+v", len(res), res)
	}
	if !pg.HasMore || pg.NextCursor != "CUR1" {
		t.Errorf("paging = %+v", pg)
	}
	r := res[0]
	if r.ID != "abc123" || r.Title != "Naruto" || r.Image != "https://img.example/n.jpg" || r.Format != "TV" || r.Status != "FINISHED" || r.Year != 2002 || r.Episodes != 220 {
		t.Errorf("res[0] = %+v", r)
	}
	if len(r.Aliases) != 1 || r.Aliases[0] != "ナルト" {
		t.Errorf("res[0].Aliases = %+v, want [ナルト]", r.Aliases)
	}
	r = res[1]
	if r.ID != "def456" || r.Title != "Bleach" || r.Image != "https://img.example/b.jpg" || r.Year != 2004 || r.Episodes != 366 {
		t.Errorf("res[1] = %+v", r)
	}
}

func TestStreamDirectAndHeaders(t *testing.T) {
	p := NewProvider()
	q := url.Values{"referer": {"https://ultracloud.cc/"}, "origin": {"https://ultracloud.cc"}}
	src := p.Stream(context.Background(), "https://violet12.example/m/KEY/master.m3u8", q)
	if src.Type != "hls" || src.Source != "https://violet12.example/m/KEY/master.m3u8" {
		t.Errorf("src = %+v", src)
	}
	if src.Headers["Referer"] != "https://ultracloud.cc/" || src.Headers["Origin"] != "https://ultracloud.cc" {
		t.Errorf("headers = %+v", src.Headers)
	}
	// Invalid header values are dropped.
	src = p.Stream(context.Background(), "https://violet12.example/m/KEY/master.m3u8", url.Values{"referer": {"javascript:alert(1)"}})
	if len(src.Headers) != 0 {
		t.Errorf("headers should be empty, got %+v", src.Headers)
	}
	if src := p.Stream(context.Background(), "not a url", nil); src.Type != "embed" || src.Error == "" {
		t.Errorf("invalid url src = %+v", src)
	}
}

func TestSeasonMismatchFallbackForServers(t *testing.T) {
	blocked := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "Attention Required! | Cloudflare", http.StatusForbidden)
	}))
	defer blocked.Close()

	fb := fakeFB{
		search: []provider.SearchResult{
			{ID: "gintama-season-4-xolmv", Title: "Gintama Season 4", Episodes: 51},
		},
		eps: map[string][]provider.Episode{
			"gintama-season-4-xolmv": {{Number: 1, ID: "gintama-ep1", Title: "Episode 1"}},
		},
		servers: map[string][]provider.Server{
			"gintama-ep1": {{Type: "sub", Name: "Vidstream-2", URL: "https://megaplay.buzz/stream/s-2/12352/sub"}},
		},
	}
	p := &Provider{
		C:      &Client{Base: blocked.URL, HTTP: blocked.Client(), UserAgent: "test"},
		titles: map[string]string{"20996": "Gintama Season 3"},
		aw:     fakeFB{},
		an:     fb,
	}
	// AniList's "Season 3" vs aniyan's "Season 4": same base, different tail.
	servers, err := p.Servers(context.Background(), "20996:1", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(servers) != 1 || servers[0].Name != "aniyan · Vidstream-2" {
		t.Fatalf("season-mismatch servers = %+v", servers)
	}
}

func TestCircuitBreakerSkipsOriginAfter403s(t *testing.T) {
	var hits int32
	var status int32 = http.StatusForbidden
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		code := int(atomic.LoadInt32(&status))
		if code == http.StatusOK {
			_, _ = w.Write(encodeCatalogForTest(t, `{"data":[{"id":"abc"}]}`))
			return
		}
		http.Error(w, "<html>Attention Required! | Cloudflare</html>", code)
	}))
	defer srv.Close()

	p := &Provider{
		C:       &Client{Base: srv.URL, HTTP: srv.Client(), UserAgent: "test"},
		matches: cache.New[fallbackMatch](10, time.Minute),
	}

	// Two 403s are below the threshold: the next call still hits the origin.
	for i := 0; i < breakerThreshold-1; i++ {
		if _, err := p.get(context.Background(), "/api/v1/anime", nil); err == nil {
			t.Fatalf("call %d should fail", i)
		}
	}
	if got := atomic.LoadInt32(&hits); got != breakerThreshold-1 {
		t.Fatalf("hits = %d, want %d", got, breakerThreshold-1)
	}

	// A successful response resets the streak.
	atomic.StoreInt32(&status, http.StatusOK)
	if _, err := p.get(context.Background(), "/api/v1/anime", nil); err != nil {
		t.Fatalf("reset call: %v", err)
	}
	atomic.StoreInt32(&status, http.StatusForbidden)
	for i := 0; i < breakerThreshold-1; i++ {
		_, _ = p.get(context.Background(), "/api/v1/anime", nil)
	}
	if !p.originAlive() {
		t.Fatal("breaker should still be closed below threshold after reset")
	}
	// Threshold-th consecutive 403 opens the breaker.
	_, _ = p.get(context.Background(), "/api/v1/anime", nil)
	if p.originAlive() {
		t.Fatal("breaker should be open after threshold 403s")
	}
	// While open, no HTTP request reaches the origin.
	hitsAfterOpen := atomic.LoadInt32(&hits)
	for i := 0; i < 5; i++ {
		if _, err := p.get(context.Background(), "/api/v1/anime", nil); !errors.Is(err, errOriginDead) {
			t.Fatalf("open breaker err = %v, want errOriginDead", err)
		}
	}
	if got := atomic.LoadInt32(&hits); got != hitsAfterOpen {
		t.Errorf("origin hit %d more times while breaker open", got-hitsAfterOpen)
	}

	// Once the cooldown elapses the breaker lets a probe through.
	p.breakerMu.Lock()
	p.deadUntil = time.Now().Add(-time.Second)
	p.breakerMu.Unlock()
	atomic.StoreInt32(&status, http.StatusOK)
	if _, err := p.get(context.Background(), "/api/v1/anime", nil); err != nil {
		t.Fatalf("probe after cooldown: %v", err)
	}
	if !p.originAlive() {
		t.Error("breaker should be closed after successful probe")
	}
}

const playWithBeeConfig = `{"tracks":[
  {"track":"ssub","providers":[
    {"provider":"bee","servers":[{"server":"Vidstream-1","headers":{"Referer":"https://megaplay.buzz/"},"streams":[{"url":"https://fetch1.nexabloom.top/anime/ID/master.m3u8?token=T","format":"hls"}]}]},
    {"provider":"sun","servers":[{"server":"icarus-2-1","streams":[{"url":"https://violet12.coastgoldhoney.top/m/KEY/master.m3u8","format":"hls"}]}]}
  ]}],
 "config":{"bee":{"hls":{"query":{"enabled":true,"params":{"skip":"8sG45"}}},"proxy":{"rotate":false,"segments":true}},
           "sun":{"hls":{"query":{"enabled":false,"params":{"skip":"nope"}}}}}}`

func TestParsePlayConfigRecordsQueryParams(t *testing.T) {
	var got map[string]url.Values
	_, err := parsePlayConfig([]byte(playWithBeeConfig), func(name string, params url.Values, urls []string) {
		if got == nil {
			got = map[string]url.Values{}
		}
		got[name] = params
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("want exactly the bee provider recorded, got %v", got)
	}
	if got["bee"].Get("skip") != "8sG45" {
		t.Errorf("bee params = %v", got["bee"])
	}
}

func TestStreamAttachesQueryForKnownHost(t *testing.T) {
	p := NewProvider()
	p.rememberQuery("fetch1.nexabloom.top", url.Values{"skip": {"8sG45"}})
	src := p.Stream(context.Background(), "https://fetch1.nexabloom.top/anime/ID/master.m3u8?token=T", nil)
	if src.Type != "hls" {
		t.Fatalf("type = %s", src.Type)
	}
	if src.Query["skip"] == nil || src.Query["skip"][0] != "8sG45" {
		t.Errorf("query = %v", src.Query)
	}
	// Unknown host gets no params; the map is not shared.
	src = p.Stream(context.Background(), "https://other.example/master.m3u8", nil)
	if src.Query != nil {
		t.Errorf("query should be nil for unknown host, got %v", src.Query)
	}
}

func TestAliasFallbackMatchesAlternateTitle(t *testing.T) {
	blocked := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "<html>Attention Required! | Cloudflare</html>", http.StatusForbidden)
	}))
	defer blocked.Close()

	al := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Query string `json:"query"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("bad anilist request: %v", err)
			http.Error(w, "bad", 400)
			return
		}
		if !strings.Contains(req.Query, "Media(id") || !strings.Contains(req.Query, "synonyms") {
			http.Error(w, "unexpected query: "+req.Query, 400)
			return
		}
		_, _ = io.WriteString(w, `{"data":{"Media":{
		  "id":114129,
		  "title":{"english":"Gintama: THE VERY FINAL","romaji":"Gintama: The FINAL","native":"銀魂 THE FINAL"},
		  "synonyms":["Gintama: The Final Movie"],
		  "episodes":1,"format":"MOVIE"}}}`)
	}))
	defer al.Close()

	// aniyan only knows the romaji title; aniwatch finds nothing.
	fb := fakeFB{
		searchFunc: func(query string) []provider.SearchResult {
			if query != "Gintama: The FINAL" {
				return nil
			}
			return []provider.SearchResult{{ID: "gintama-the-final-7xojm", Title: "Gintama: The Final", Episodes: 1}}
		},
		eps: map[string][]provider.Episode{
			"gintama-the-final-7xojm": {{Number: 1, ID: "90525", Title: "Full"}},
		},
		servers: map[string][]provider.Server{
			"90525": {{Type: "sub", Name: "Vidstream-2", URL: "https://megaplay.buzz/stream/s-2/78997/sub"}},
		},
	}
	p := &Provider{
		C:  &Client{Base: blocked.URL, HTTP: blocked.Client(), UserAgent: "test"},
		aw: fakeFB{},
		an: fb,
		al: &anilist.Provider{C: &anilist.Client{Base: al.URL, HTTP: al.Client()}},
	}

	eps, err := p.Episodes(context.Background(), "114129", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(eps) != 1 || eps[0].ID != "114129:1" || eps[0].Title != "Full" {
		t.Fatalf("alias episodes = %+v", eps)
	}

	servers, err := p.Servers(context.Background(), "114129:1", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(servers) != 1 || servers[0].Name != "aniyan · Vidstream-2" || servers[0].URL != "https://megaplay.buzz/stream/s-2/78997/sub" {
		t.Fatalf("alias servers = %+v", servers)
	}
}

func TestOpenBreakerSkipsLegacyAndFallsBack(t *testing.T) {
	var hits int32
	blocked := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		http.Error(w, "Attention Required! | Cloudflare", http.StatusForbidden)
	}))
	defer blocked.Close()

	fb := fakeFB{
		search: []provider.SearchResult{{ID: "naruto-1", Title: "Naruto", Episodes: 3}},
		eps: map[string][]provider.Episode{
			"naruto-1": {{Number: 1, ID: "ep-1", Title: "Episode 1"}},
		},
		servers: map[string][]provider.Server{
			"ep-1": {{Type: "sub", Name: "Vidstream-2", URL: "https://megaplay.buzz/stream/s-2/1/sub"}},
		},
	}
	p := &Provider{
		C:      &Client{Base: blocked.URL, HTTP: blocked.Client(), UserAgent: "test"},
		titles: map[string]string{"20": "Naruto"},
		aw:     fakeFB{},
		an:     fb,
	}
	p.deadUntil = time.Now().Add(time.Minute)

	servers, err := p.Servers(context.Background(), "20:1", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(servers) != 1 || servers[0].Name != "aniyan · Vidstream-2" {
		t.Fatalf("servers = %+v", servers)
	}
	if got := atomic.LoadInt32(&hits); got != 0 {
		t.Errorf("open breaker hit origin %d times", got)
	}

	// No fallback available: the open-breaker error is reported once, without
	// a redundant legacy-fallback wrap.
	p2 := &Provider{
		C:      &Client{Base: blocked.URL, HTTP: blocked.Client(), UserAgent: "test"},
		titles: map[string]string{"20": "Naruto"},
		aw:     fakeFB{},
		an:     fakeFB{},
	}
	p2.deadUntil = time.Now().Add(time.Minute)
	_, err = p2.Servers(context.Background(), "20:1", nil)
	if err == nil {
		t.Fatal("want error when no fallback matches")
	}
	if !errors.Is(err, errOriginDead) {
		t.Errorf("error should wrap errOriginDead, got: %v", err)
	}
	if strings.Contains(err.Error(), "legacy fallback") {
		t.Errorf("error should not include legacy fallback while breaker is open: %v", err)
	}
	if got := atomic.LoadInt32(&hits); got != 0 {
		t.Errorf("open breaker hit origin %d times", got)
	}
}

func TestServersRemembersHostQuery(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(playWithBeeConfig))
	}))
	defer srv.Close()

	p := &Provider{C: &Client{Base: srv.URL, HTTP: srv.Client(), UserAgent: "test"}}
	servers, err := p.Servers(context.Background(), "abc:8", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(servers) != 2 {
		t.Fatalf("want 2 servers, got %d", len(servers))
	}
	q := p.queryForHost("fetch1.nexabloom.top")
	if q == nil || q.Get("skip") != "8sG45" {
		t.Fatalf("hostQuery after Servers = %v", q)
	}
	if q2 := p.queryForHost("violet12.coastgoldhoney.top"); q2 != nil {
		t.Errorf("sun host should have no params, got %v", q2)
	}
}
