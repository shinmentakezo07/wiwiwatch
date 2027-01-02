package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"aniwatchproxy/internal/cache"
	"aniwatchproxy/internal/provider"
)

// newTestHandler builds the gateway without the background catalog prewarm so
// tests never hit live upstreams or leak the warmup goroutine.
func newTestHandler() http.Handler {
	return NewWithOptions(Options{DisableWarmup: true})
}

type fakeProvider struct {
	name     string
	caps     []string
	page     provider.SearchPage
	err      error
	searchFn func(query string) (provider.SearchPage, error)
	calls    int32
	eps      []provider.Episode
	epsCalls int32
	epsErr   error
}

func (f *fakeProvider) Info() provider.Info {
	caps := f.caps
	if len(caps) == 0 {
		caps = []string{"search"}
	}
	return provider.Info{Name: f.name, Capabilities: caps}
}

func (f *fakeProvider) Search(_ context.Context, query string, _ url.Values) (provider.SearchPage, error) {
	atomic.AddInt32(&f.calls, 1)
	if f.searchFn != nil {
		return f.searchFn(query)
	}
	return f.page, f.err
}

func (f *fakeProvider) Catalog(context.Context, string, url.Values) (provider.SearchPage, error) {
	atomic.AddInt32(&f.calls, 1)
	return f.page, f.err
}

func (f *fakeProvider) Episodes(context.Context, string, url.Values) ([]provider.Episode, error) {
	atomic.AddInt32(&f.epsCalls, 1)
	return f.eps, f.epsErr
}

func (f *fakeProvider) Servers(context.Context, string, url.Values) ([]provider.Server, error) {
	return nil, nil
}

func (f *fakeProvider) Stream(context.Context, string, url.Values) provider.Source {
	return provider.Source{Type: "embed"}
}

func TestHLSProxyRewritesPlaylistAndStreamsSegment(t *testing.T) {
	t.Setenv("HLS_ALLOWED_HOSTS", "127.0.0.1")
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

	h := newTestHandler()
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
	t.Setenv("HLS_ALLOWED_HOSTS", "127.0.0.1")
	var gotReferer string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotReferer = r.Header.Get("Referer")
		w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
		_, _ = io.WriteString(w, "#EXTM3U\n#EXTINF:4,\nseg0.ts\n")
	}))
	defer up.Close()

	h := newTestHandler()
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

func TestHLSProxyAppliesExtraQueryParams(t *testing.T) {
	t.Setenv("HLS_ALLOWED_HOSTS", "127.0.0.1")
	var upstreamRaw string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamRaw = r.URL.RawQuery
		w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
		_, _ = io.WriteString(w, "#EXTM3U\n#EXTINF:4,\nseg0.ts\n")
	}))
	defer up.Close()

	h := newTestHandler()
	q := url.QueryEscape(up.URL + "/hls/index.m3u8?token=T")
	extra := url.QueryEscape("skip=8sG45")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/hls?url="+q+"&q="+extra, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("playlist status = %d, body=%s", rec.Code, rec.Body)
	}
	if !strings.Contains(upstreamRaw, "token=T") || !strings.Contains(upstreamRaw, "skip=8sG45") {
		t.Errorf("upstream query = %q, want token and skip present", upstreamRaw)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "&q="+extra) {
		t.Errorf("rewritten segment lost q: %s", body)
	}
}

func TestHLSAllowlist(t *testing.T) {
	t.Setenv("HLS_ALLOWED_HOSTS", "allowed.example, cdn.example")
	h := newTestHandler()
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
		searchCache: cache.New[provider.SearchPage](500, searchCacheTTL),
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

func TestUnifiedSearchGroupsCanonicalTitleVariants(t *testing.T) {
	a := &fakeProvider{name: "meta", caps: []string{"search", "metadata"}, page: provider.SearchPage{
		Results: []provider.SearchResult{
			{ID: "1", Title: "Attack on Titan 2nd Season", Image: "https://img/meta.jpg"},
			{ID: "2", Title: "Naruto: Shippuden"},
		},
	}}
	b := &fakeProvider{name: "stream", page: provider.SearchPage{
		Results: []provider.SearchResult{
			{ID: "aot-s2", Title: "Attack on Titan Season 2"},
			{ID: "naruto", Title: "Naruto"},
			{ID: "naruto-dub", Title: "NARUTO (Dub)"},
		},
	}}
	results := buildUnified("attack on titan 2nd season", []string{"meta", "stream"}, map[string]provider.SearchPage{
		"meta": a.page, "stream": b.page,
	})
	if len(results) != 3 {
		t.Fatalf("want 3 groups, got %d: %+v", len(results), results)
	}
	aot := results[0]
	if len(aot.Providers) != 2 || aot.Providers["meta"].ID != "1" || aot.Providers["stream"].ID != "aot-s2" {
		t.Errorf("aot group = %+v", aot)
	}
	if aot.NormalizedTitle != "attack on titan season 2" {
		t.Errorf("normalizedTitle = %q", aot.NormalizedTitle)
	}
	// "Naruto" and provider-qualified "NARUTO (Dub)" merge; Shippuden stays separate.
	narutoGroups := 0
	for _, r := range results {
		if r.NormalizedTitle == "naruto" {
			narutoGroups++
			if len(r.Providers) != 1 || r.Providers["stream"].ID != "naruto" {
				t.Errorf("naruto group = %+v", r)
			}
		}
	}
	if narutoGroups != 1 {
		t.Errorf("naruto groups = %d, want 1: %+v", narutoGroups, results)
	}
}

func TestUnifiedSearchAliasGroupingAndMetadata(t *testing.T) {
	stream := &fakeProvider{name: "aniyan", page: provider.SearchPage{
		Results: []provider.SearchResult{{
			ID: "gintama-final", Title: "Gintama: The Final",
			Image: "https://img/stream.jpg", Description: "stream desc",
			Format: "Movie", Year: 2021,
		}},
	}}
	meta := &fakeProvider{name: "anilist", caps: []string{"search", "metadata"}, page: provider.SearchPage{
		Results: []provider.SearchResult{{
			ID: "114129", Title: "Gintama: THE VERY FINAL",
			Aliases: []string{"Gintama: The Final"},
			Image:   "https://img/meta.jpg", Description: "meta desc",
			Format: "MOVIE", Year: 2021, Episodes: 1,
		}},
	}}
	s := &server{providers: map[string]provider.Provider{"aniyan": stream, "anilist": meta}}
	pages := map[string]provider.SearchPage{"aniyan": stream.page, "anilist": meta.page}

	// Search: alias-linked listings merge; metadata fields win even when the
	// streaming provider comes first in the fan-out order.
	results := s.buildUnified("gintama the final", []string{"aniyan", "anilist"}, pages)
	if len(results) != 1 {
		t.Fatalf("want 1 merged group, got %d: %+v", len(results), results)
	}
	g := results[0]
	if len(g.Providers) != 2 || g.Providers["anilist"].ID != "114129" || g.Providers["aniyan"].ID != "gintama-final" {
		t.Errorf("providers = %+v", g.Providers)
	}
	if g.Image != "https://img/meta.jpg" || g.Description != "meta desc" || g.Format != "MOVIE" || g.Episodes != 1 {
		t.Errorf("metadata not preferred from metadata provider: %+v", g)
	}

	// Catalog (no query): the metadata provider's title is preferred.
	catalog := s.buildUnified("", []string{"aniyan", "anilist"}, pages)
	if len(catalog) != 1 {
		t.Fatalf("want 1 catalog group, got %d: %+v", len(catalog), catalog)
	}
	if catalog[0].Title != "Gintama: THE VERY FINAL" || catalog[0].NormalizedTitle != "gintama the very final" {
		t.Errorf("catalog group title = %q / %q", catalog[0].Title, catalog[0].NormalizedTitle)
	}
	if len(catalog[0].Providers) != 2 {
		t.Errorf("catalog providers = %+v", catalog[0].Providers)
	}
}

func TestUnifiedSearchFuzzyPluralGrouping(t *testing.T) {
	pages := map[string]provider.SearchPage{
		"aniyan":  {Results: []provider.SearchResult{{ID: "titan", Title: "Tokyo Revengers: War of the Three Titan Arc"}}},
		"reanime": {Results: []provider.SearchResult{{ID: "titans", Title: "Tokyo Revengers: War of the Three Titans Arc"}}},
	}
	results := buildUnified("tokyo revengers war of the three titans arc", []string{"aniyan", "reanime"}, pages)
	if len(results) != 1 {
		t.Fatalf("plural variants should merge, got %d groups: %+v", len(results), results)
	}
	if len(results[0].Providers) != 2 || results[0].Providers["aniyan"].ID != "titan" || results[0].Providers["reanime"].ID != "titans" {
		t.Errorf("merged providers = %+v", results[0].Providers)
	}
}

func TestUnifiedSearchRanksAliases(t *testing.T) {
	pages := map[string]provider.SearchPage{
		"anilist": {Results: []provider.SearchResult{{
			ID: "16498", Title: "Attack on Titan", Aliases: []string{"Shingeki no Kyojin"},
		}}},
		"reanime": {Results: []provider.SearchResult{{
			ID: "chimi", Title: "Shingeki no Kyojin: Chimi Kyara Gekijou - Rivai-han",
		}}},
	}
	results := buildUnified("shingeki no kyojin", []string{"anilist", "reanime"}, pages)
	if len(results) != 2 {
		t.Fatalf("want 2 groups, got %d: %+v", len(results), results)
	}
	if results[0].Title != "Attack on Titan" || results[0].Providers["anilist"].ID != "16498" {
		t.Errorf("alias match should rank first: %+v", results[0])
	}
}

func TestUnifiedCatalogMergesAliasAndFuzzyVariants(t *testing.T) {
	meta := &fakeProvider{name: "anilist", caps: []string{"search", "metadata"}}
	s := &server{providers: map[string]provider.Provider{"anilist": meta, "aniyan": &fakeProvider{name: "aniyan"}, "reanime": &fakeProvider{name: "reanime"}}}
	pages := map[string]provider.SearchPage{
		"anilist": {Results: []provider.SearchResult{{
			ID: "114129", Title: "Gintama: THE VERY FINAL", Aliases: []string{"Gintama: The Final"},
			Image: "https://img/meta.jpg", Description: "meta desc",
		}}},
		"aniyan": {Results: []provider.SearchResult{
			{ID: "gintama-final", Title: "Gintama: The Final"},
			{ID: "titan", Title: "Tokyo Revengers: War of the Three Titan Arc"},
		}},
		"reanime": {Results: []provider.SearchResult{
			{ID: "titans", Title: "Tokyo Revengers: War of the Three Titans Arc"},
		}},
	}
	results := s.buildUnified("", []string{"anilist", "aniyan", "reanime"}, pages)
	if len(results) != 2 {
		t.Fatalf("want 2 merged catalog groups, got %d: %+v", len(results), results)
	}
	byTitle := map[string]*unifiedResult{}
	for _, r := range results {
		byTitle[r.Title] = r
	}
	gintama := byTitle["Gintama: THE VERY FINAL"]
	if gintama == nil || len(gintama.Providers) != 2 || gintama.Providers["aniyan"].ID != "gintama-final" {
		t.Errorf("gintama group = %+v", gintama)
	} else if gintama.Image != "https://img/meta.jpg" || gintama.Description != "meta desc" {
		t.Errorf("gintama metadata = %+v", gintama)
	}
	tokyo := byTitle["Tokyo Revengers: War of the Three Titan Arc"]
	if tokyo == nil || len(tokyo.Providers) != 2 || tokyo.Providers["reanime"].ID != "titans" {
		t.Errorf("tokyo group = %+v", tokyo)
	}
}

func TestUnifiedSearchExpandsAlternateTitleAndClearsError(t *testing.T) {
	meta := &fakeProvider{name: "anilist", caps: []string{"search", "metadata"}, page: provider.SearchPage{
		Results: []provider.SearchResult{{
			ID: "16498", Title: "Attack on Titan", Aliases: []string{"Shingeki no Kyojin"},
		}},
	}}
	var mu sync.Mutex
	var queries []string
	stream := &fakeProvider{name: "aniwatch", searchFn: func(query string) (provider.SearchPage, error) {
		mu.Lock()
		queries = append(queries, query)
		mu.Unlock()
		if query == "Attack on Titan" {
			return provider.SearchPage{Results: []provider.SearchResult{{ID: "20035", Title: "Attack on Titan"}}}, nil
		}
		return provider.SearchPage{}, context.DeadlineExceeded
	}}
	s := &server{
		providers:   map[string]provider.Provider{"anilist": meta, "aniwatch": stream},
		searchCache: cache.New[provider.SearchPage](500, searchCacheTTL),
	}
	rec := httptest.NewRecorder()
	s.handleUnifiedSearch(rec, httptest.NewRequest(http.MethodGet, "/api/search?q=Shingeki+no+Kyojin&providers=anilist,aniwatch", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body)
	}
	var got struct {
		Results []unifiedResult   `json:"results"`
		Errors  map[string]string `json:"errors"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Results) != 1 || got.Results[0].Title != "Attack on Titan" {
		t.Fatalf("results = %+v", got.Results)
	}
	if len(got.Results[0].Providers) != 2 || got.Results[0].Providers["aniwatch"].ID != "20035" {
		t.Errorf("providers = %+v", got.Results[0].Providers)
	}
	if _, ok := got.Errors["aniwatch"]; ok {
		t.Errorf("expansion success should clear provider error: %+v", got.Errors)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(queries) != 2 || queries[0] != "Shingeki no Kyojin" || queries[1] != "Attack on Titan" {
		t.Errorf("aniwatch queries = %+v, want original + alias", queries)
	}
}

func TestUnifiedMatchExpandsAlternateTitle(t *testing.T) {
	meta := &fakeProvider{name: "anilist", caps: []string{"search", "metadata"}, searchFn: func(query string) (provider.SearchPage, error) {
		if query != "Gintama: THE VERY FINAL" {
			return provider.SearchPage{}, nil
		}
		return provider.SearchPage{Results: []provider.SearchResult{{
			ID: "114129", Title: "Gintama: THE VERY FINAL", Aliases: []string{"Gintama: The Final"},
			Image: "https://img/meta.jpg",
		}}}, nil
	}}
	var mu sync.Mutex
	var aniwatchQueries []string
	aniwatch := &fakeProvider{name: "aniwatch", searchFn: func(query string) (provider.SearchPage, error) {
		mu.Lock()
		aniwatchQueries = append(aniwatchQueries, query)
		mu.Unlock()
		if query == "Gintama: The Final" {
			return provider.SearchPage{Results: []provider.SearchResult{{ID: "33012", Title: "Gintama: The Final"}}}, nil
		}
		return provider.SearchPage{}, nil
	}}
	aniyan := &fakeProvider{name: "aniyan", page: provider.SearchPage{
		Results: []provider.SearchResult{{ID: "gintama-the-final", Title: "Gintama: The Final"}},
	}}
	s := &server{
		providers:   map[string]provider.Provider{"anilist": meta, "aniwatch": aniwatch, "aniyan": aniyan},
		searchCache: cache.New[provider.SearchPage](500, searchCacheTTL),
	}
	rec := httptest.NewRecorder()
	s.handleUnifiedMatch(rec, httptest.NewRequest(http.MethodGet, "/api/match?title=Gintama%3A+THE+VERY+FINAL&providers=anilist,aniwatch,aniyan", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body)
	}
	var got struct {
		Match *unifiedResult `json:"match"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Match == nil {
		t.Fatal("match = nil")
	}
	if got.Match.Title != "Gintama: THE VERY FINAL" {
		t.Errorf("match title = %q", got.Match.Title)
	}
	if len(got.Match.Providers) != 3 ||
		got.Match.Providers["anilist"].ID != "114129" ||
		got.Match.Providers["aniwatch"].ID != "33012" ||
		got.Match.Providers["aniyan"].ID != "gintama-the-final" {
		t.Errorf("match providers = %+v", got.Match.Providers)
	}
	// aniyan already returned the alternate title, so only aniwatch needed
	// expansion; it tried the original query then the alias.
	if n := atomic.LoadInt32(&aniyan.calls); n != 1 {
		t.Errorf("aniyan calls = %d, want 1 (no expansion needed)", n)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(aniwatchQueries) != 2 || aniwatchQueries[0] != "Gintama: THE VERY FINAL" || aniwatchQueries[1] != "Gintama: The Final" {
		t.Errorf("aniwatch queries = %+v", aniwatchQueries)
	}
}

func TestUnifiedMatchPrefersStreamingAndMergesProviders(t *testing.T) {
	meta := &fakeProvider{name: "anilist", caps: []string{"search", "metadata"}, page: provider.SearchPage{
		Results: []provider.SearchResult{{ID: "20", Title: "Attack on Titan 2nd Season"}},
	}}
	stream := &fakeProvider{name: "aniyan", page: provider.SearchPage{
		Results: []provider.SearchResult{
			{ID: "aot-s1", Title: "Attack on Titan"},
			{ID: "aot-s2", Title: "Attack on Titan Season 2"},
		},
	}}
	s := &server{
		providers:   map[string]provider.Provider{"anilist": meta, "aniyan": stream},
		searchCache: cache.New[provider.SearchPage](500, searchCacheTTL),
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/match?title=Attack+on+Titan+2nd+Season", nil)
	s.handleUnifiedMatch(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body)
	}
	var got struct {
		Match *unifiedResult `json:"match"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Match == nil {
		t.Fatal("match = nil")
	}
	if got.Match.Providers["anilist"].ID != "20" || got.Match.Providers["aniyan"].ID != "aot-s2" {
		t.Errorf("match providers = %+v", got.Match.Providers)
	}
	if len(got.Match.Providers) != 2 {
		t.Errorf("season 1 should not merge into season 2: %+v", got.Match.Providers)
	}
	// No strict/prefix match -> null.
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/match?title=Unrelated+Show", nil)
	s.handleUnifiedMatch(rec, req)
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Match != nil {
		t.Errorf("unrelated match = %+v", got.Match)
	}
}

func TestSearchCache(t *testing.T) {
	f := &fakeProvider{name: "fake", page: provider.SearchPage{Results: []provider.SearchResult{{ID: "1", Title: "Naruto"}}, Page: 1}}
	s := &server{providers: map[string]provider.Provider{"fake": f}, searchCache: cache.New[provider.SearchPage](500, searchCacheTTL)}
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

func TestEpisodesCache(t *testing.T) {
	f := &fakeProvider{name: "fake", eps: []provider.Episode{{Number: 1, ID: "1:1", Title: "Ep 1"}}}
	s := &server{
		providers:    map[string]provider.Provider{"fake": f},
		searchCache:  cache.New[provider.SearchPage](500, searchCacheTTL),
		episodeCache: cache.New[[]provider.Episode](500, episodeCacheTTL),
	}
	for i := 0; i < 3; i++ {
		eps, err := s.cachedEpisodes(context.Background(), "fake", f, "1", url.Values{})
		if err != nil || len(eps) != 1 || eps[0].ID != "1:1" {
			t.Fatalf("cachedEpisodes = %+v, %v", eps, err)
		}
	}
	if n := atomic.LoadInt32(&f.epsCalls); n != 1 {
		t.Errorf("upstream Episodes called %d times, want 1", n)
	}
	// Different anime id is a different cache key.
	_, _ = s.cachedEpisodes(context.Background(), "fake", f, "2", url.Values{})
	if n := atomic.LoadInt32(&f.epsCalls); n != 2 {
		t.Errorf("Episodes called %d times after id change, want 2", n)
	}
	// Returned slice is a copy.
	eps, _ := s.cachedEpisodes(context.Background(), "fake", f, "1", url.Values{})
	eps[0].Title = "mutated"
	again, _ := s.cachedEpisodes(context.Background(), "fake", f, "1", url.Values{})
	if again[0].Title == "mutated" {
		t.Error("cache returned shared slice")
	}
	// Errors and empty lists are not cached.
	bad := &fakeProvider{name: "bad", epsErr: context.DeadlineExceeded}
	for i := 0; i < 2; i++ {
		_, _ = s.cachedEpisodes(context.Background(), "bad", bad, "1", url.Values{})
	}
	if n := atomic.LoadInt32(&bad.epsCalls); n != 2 {
		t.Errorf("error result was cached, calls=%d", n)
	}
	empty := &fakeProvider{name: "empty"}
	for i := 0; i < 2; i++ {
		_, _ = s.cachedEpisodes(context.Background(), "empty", empty, "1", url.Values{})
	}
	if n := atomic.LoadInt32(&empty.epsCalls); n != 2 {
		t.Errorf("empty result was cached, calls=%d", n)
	}
}

func TestEpisodesEnrichedWithAniListThumbnails(t *testing.T) {
	f := &fakeProvider{name: "fake", eps: []provider.Episode{
		{Number: 1, ID: "1:1", Title: "Ep 1"},
		{Number: 2, ID: "1:2", Title: "Ep 2"},
	}}
	al := &fakeProvider{name: "anilist",
		page: provider.SearchPage{Results: []provider.SearchResult{{ID: "77", Title: "Cowboy Bebop"}}},
		eps:  []provider.Episode{{Number: 1, ID: "1", Title: "Romance", Image: "https://img/e1.jpg"}},
	}
	s := &server{
		providers:    map[string]provider.Provider{"fake": f, "anilist": al},
		searchCache:  cache.New[provider.SearchPage](500, searchCacheTTL),
		episodeCache: cache.New[[]provider.Episode](500, episodeCacheTTL),
	}
	get := func(title string) []provider.Episode {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/api/fake/episodes/9?title="+title, nil)
		req.SetPathValue("provider", "fake")
		req.SetPathValue("id", "9")
		s.handleEpisodes(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d body=%s", rec.Code, rec.Body)
		}
		var got struct {
			Episodes []provider.Episode `json:"episodes"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		return got.Episodes
	}
	eps := get("Cowboy+Bebop")
	if len(eps) != 2 || eps[0].Image != "https://img/e1.jpg" || eps[1].Image != "" {
		t.Fatalf("enriched = %+v", eps)
	}
	// Thumbnail lookups are cached per title: repeat calls skip AniList.
	get("Cowboy+Bebop")
	if n := atomic.LoadInt32(&al.epsCalls); n != 1 {
		t.Errorf("anilist Episodes called %d times, want 1", n)
	}
	// Unmatched title: no images, response still 200.
	eps = get("Totally+Different")
	if len(eps) != 2 || eps[0].Image != "" {
		t.Fatalf("unmatched = %+v", eps)
	}
}

func TestBadURLsRejected(t *testing.T) {
	h := newTestHandler()
	for _, path := range []string{"/api/hls?url=javascript:alert(1)", "/api/aniwatch/stream?url=ftp://x", "/api/aniwatch/episodes/abc", "/api/aniwatch/servers/1;2", "/api/aniyan/search", "/api/reanime/search?q=", "/api/search", "/api/match"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s status = %d, want 400", path, rec.Code)
		}
	}
}

func TestIndexServed(t *testing.T) {
	h := newTestHandler()
	// SPA shell is served for the root and for client-side routes.
	for _, path := range []string{"/", "/search?q=naruto", "/anime/aniwatch/1"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `id="root"`) {
			t.Errorf("%s status=%d", path, rec.Code)
		}
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/nope", nil))
	if rec.Code != http.StatusNotFound {
		t.Errorf("unknown api status = %d, want 404", rec.Code)
	}
}

func TestProvidersEndpointAndRouting(t *testing.T) {
	h := newTestHandler()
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
	h := newTestHandler()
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

type panickyProvider struct{ *fakeProvider }

func (p *panickyProvider) Search(context.Context, string, url.Values) (provider.SearchPage, error) {
	panic("boom")
}

func TestFetchPagesReturnsPartialResultsOnDeadline(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	fast := &fakeProvider{name: "fast", page: provider.SearchPage{
		Results: []provider.SearchResult{{ID: "1", Title: "Naruto"}},
		HasMore: true,
	}}
	slow := &fakeProvider{name: "slow", searchFn: func(string) (provider.SearchPage, error) {
		<-release
		return provider.SearchPage{}, nil
	}}
	s := &server{providers: map[string]provider.Provider{"fast": fast, "slow": slow}}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	pages, errs, hasMore := s.fetchPages(ctx, []string{"fast", "slow"}, func(ctx context.Context, _ string, p provider.Provider) (provider.SearchPage, error) {
		return p.Search(ctx, "naruto", nil)
	})
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Errorf("fetchPages blocked for %v past deadline", elapsed)
	}
	if len(pages) != 1 || pages["fast"].Results[0].ID != "1" || !hasMore {
		t.Errorf("partial pages = %+v hasMore=%v", pages, hasMore)
	}
	if errs["slow"] == "" {
		t.Errorf("slow provider should be reported in errors: %+v", errs)
	}
	if _, ok := errs["fast"]; ok {
		t.Errorf("fast provider should not have an error: %+v", errs)
	}
}

func TestUnifiedSearchSurvivesProviderPanic(t *testing.T) {
	healthy := &fakeProvider{name: "ok", page: provider.SearchPage{
		Results: []provider.SearchResult{{ID: "1", Title: "Naruto"}},
	}}
	s := &server{providers: map[string]provider.Provider{
		"ok":  healthy,
		"bad": &panickyProvider{&fakeProvider{name: "bad"}},
	}}
	rec := httptest.NewRecorder()
	s.handleUnifiedSearch(rec, httptest.NewRequest(http.MethodGet, "/api/search?q=naruto", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	var body struct {
		Results []unifiedResult   `json:"results"`
		Errors  map[string]string `json:"errors"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Results) != 1 {
		t.Errorf("results = %d, want 1 from the healthy provider", len(body.Results))
	}
	if !strings.Contains(body.Errors["bad"], "panic") {
		t.Errorf("errors[bad] = %q, want a panic message", body.Errors["bad"])
	}
}

func TestHLSRejectsRedirectOutsideAllowlist(t *testing.T) {
	evil := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "should not be reached")
	}))
	defer evil.Close()

	// localhost is a different hostname from 127.0.0.1, so only the redirect
	// check can stop the hop.
	eu, _ := url.Parse(evil.URL)
	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://localhost:"+eu.Port()+"/seg.ts", http.StatusFound)
	}))
	defer redirector.Close()

	ru, _ := url.Parse(redirector.URL)
	t.Setenv("HLS_ALLOWED_HOSTS", ru.Hostname())
	h := newTestHandler()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet,
		"/api/hls?url="+url.QueryEscape(redirector.URL+"/seg.ts"), nil))

	if rec.Code != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502 (redirect refused); body = %s", rec.Code, rec.Body.String())
	}
}

func TestClientIPTrustProxy(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.RemoteAddr = "10.0.0.1:5555"
	r.Header.Set("X-Forwarded-For", "203.0.113.7, 10.0.0.1")

	if got := clientIP(r); got != "10.0.0.1" {
		t.Errorf("untrusted clientIP = %q, want the socket peer", got)
	}
	t.Setenv("HLS_TRUST_PROXY", "1")
	if got := clientIP(r); got != "203.0.113.7" {
		t.Errorf("trusted clientIP = %q, want the leftmost X-Forwarded-For entry", got)
	}
}

func TestWarmCatalogsPopulatesCache(t *testing.T) {
	f := &fakeProvider{
		name: "fake",
		page: provider.SearchPage{Results: []provider.SearchResult{{ID: "1", Title: "A"}}},
	}
	s := &server{
		providers:    map[string]provider.Provider{"fake": f},
		searchCache:  cache.New[provider.SearchPage](500, searchCacheTTL),
		episodeCache: cache.New[[]provider.Episode](500, episodeCacheTTL),
	}
	opts := url.Values{"page": {"1"}, "per_page": {"18"}}
	s.warmCatalogs(context.Background())
	if n := atomic.LoadInt32(&f.calls); n != int32(len(catalogSections)) {
		t.Fatalf("catalog calls = %d, want %d", n, len(catalogSections))
	}
	for _, sec := range catalogSections {
		if _, ok := s.searchCache.Get(catalogCacheKey("fake", sec, opts)); !ok {
			t.Errorf("section %q not cached", sec)
		}
	}
	pg, err := s.cachedCatalog(context.Background(), "fake", f, "trending", opts)
	if err != nil || len(pg.Results) != 1 {
		t.Fatalf("cachedCatalog = %+v, %v", pg, err)
	}
	if n := atomic.LoadInt32(&f.calls); n != int32(len(catalogSections)) {
		t.Errorf("provider called again after warmup: %d", n)
	}
}

func TestUserStateRoundTrip(t *testing.T) {
	h := newTestHandler()
	// First GET assigns the anonymous cookie and returns empty state.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/user", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("get status=%d", rec.Code)
	}
	cookie := ""
	for _, c := range rec.Result().Cookies() {
		if c.Name == "kaze_uid" {
			cookie = c.Value
		}
	}
	if cookie == "" {
		t.Fatal("no kaze_uid cookie set")
	}

	req := httptest.NewRequest(http.MethodPost, "/api/user", strings.NewReader(`{
		"history":[{"provider":"aniwatch","animeId":"1","title":"T","episodeId":"2","episodeNumber":3,"progress":5,"duration":10,"updatedAt":1}],
		"progress":{"aniwatch":{"2":[5,10]}},
		"autoplay":false,
		"recents":["one piece"],
		"watchlist":[{"provider":"aniwatch","animeId":"1","title":"T","image":"https://img/1.jpg"}]
	}`))
	req.Header.Set("Cookie", "kaze_uid="+cookie)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("post status=%d", rec.Code)
	}

	req = httptest.NewRequest(http.MethodGet, "/api/user", nil)
	req.Header.Set("Cookie", "kaze_uid="+cookie)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	body := rec.Body.String()
	for _, want := range []string{`"animeId":"1"`, `"2":[5,10]`, `"autoplay":false`, `"one piece"`, `"watchlist":[{"provider":"aniwatch","animeId":"1","title":"T","image":"https://img/1.jpg"}]`} {
		if !strings.Contains(body, want) {
			t.Errorf("state missing %s: %s", want, body)
		}
	}

	// DELETE clears everything.
	req = httptest.NewRequest(http.MethodDelete, "/api/user", nil)
	req.Header.Set("Cookie", "kaze_uid="+cookie)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	req = httptest.NewRequest(http.MethodGet, "/api/user", nil)
	req.Header.Set("Cookie", "kaze_uid="+cookie)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	body = rec.Body.String()
	if strings.Contains(body, "one piece") || strings.Contains(body, `"2":[5,10]`) || strings.Contains(body, "https://img/1.jpg") {
		t.Errorf("state not cleared: %s", body)
	}
	if !strings.Contains(body, `"watchlist":null`) {
		t.Errorf("watchlist not cleared: %s", body)
	}
}

func TestUserWatchlistRoundTrip(t *testing.T) {
	h := newTestHandler()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/user", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("get status=%d", rec.Code)
	}
	cookie := ""
	for _, c := range rec.Result().Cookies() {
		if c.Name == "kaze_uid" {
			cookie = c.Value
		}
	}
	if cookie == "" {
		t.Fatal("no kaze_uid cookie set")
	}
	if !strings.Contains(rec.Body.String(), `"watchlist":null`) {
		t.Errorf("empty state missing watchlist field: %s", rec.Body.String())
	}
	post := func(body string) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/api/user", strings.NewReader(body))
		req.Header.Set("Cookie", "kaze_uid="+cookie)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("post status=%d body=%s", rec.Code, rec.Body.String())
		}
	}
	get := func() []WatchlistEntry {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/api/user", nil)
		req.Header.Set("Cookie", "kaze_uid="+cookie)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("get status=%d", rec.Code)
		}
		var state struct {
			Watchlist []WatchlistEntry `json:"watchlist"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &state); err != nil {
			t.Fatalf("decode state: %v (%s)", err, rec.Body.String())
		}
		return state.Watchlist
	}

	// Duplicates collapse on provider+animeId keeping the first entry; the same
	// animeId under another provider stays distinct; empty keys are skipped.
	post(`{"watchlist":[
		{"provider":"anilist","animeId":"20","title":"Naruto","image":"https://img/n.jpg"},
		{"provider":"anilist","animeId":"20","title":"Duplicate"},
		{"provider":"aniwatch","animeId":"20","title":"Naruto"},
		{"provider":"","animeId":"1","title":"No provider"},
		{"provider":"anilist","animeId":"","title":"No animeId"}
	]}`)
	list := get()
	if len(list) != 2 {
		t.Fatalf("watchlist len=%d, want 2: %+v", len(list), list)
	}
	if list[0].Title != "Naruto" || list[0].Image != "https://img/n.jpg" || list[1].Provider != "aniwatch" {
		t.Errorf("unexpected deduped watchlist: %+v", list)
	}

	// Partial updates leave the watchlist alone.
	post(`{"autoplay":false}`)
	if list = get(); len(list) != 2 {
		t.Errorf("watchlist changed after unrelated POST: %+v", list)
	}

	// Entries beyond 100 are dropped (including duplicates in the payload).
	entries := make([]WatchlistEntry, 0, 110)
	for i := 0; i < 105; i++ {
		entries = append(entries, WatchlistEntry{Provider: "jikan", AnimeID: fmt.Sprintf("%d", i), Title: fmt.Sprintf("Show %d", i)})
	}
	entries = append(entries, WatchlistEntry{Provider: "jikan", AnimeID: "0", Title: "Dup"})
	payload, err := json.Marshal(map[string]any{"watchlist": entries})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	post(string(payload))
	list = get()
	if len(list) != maxWatchlist {
		t.Fatalf("watchlist len=%d, want %d", len(list), maxWatchlist)
	}
	if list[0].AnimeID != "0" || list[len(list)-1].AnimeID != "99" {
		t.Errorf("unexpected capped watchlist bounds: first=%+v last=%+v", list[0], list[len(list)-1])
	}

	// DELETE clears the watchlist.
	req := httptest.NewRequest(http.MethodDelete, "/api/user", nil)
	req.Header.Set("Cookie", "kaze_uid="+cookie)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("delete status=%d", rec.Code)
	}
	if list = get(); len(list) != 0 {
		t.Errorf("watchlist not cleared: %+v", list)
	}
}
