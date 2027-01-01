// Package api exposes the provider-neutral HTTP gateway: one normalized
// surface over every streaming backend (aniwatch, miruro, …), the shared HLS
// proxy, and the embedded test UI.
package api

import (
	"context"
	_ "embed"
	"encoding/json"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"aniwatchproxy/internal/aniwatch"
	"aniwatchproxy/internal/aniyan"
	"aniwatchproxy/internal/hls"
	"aniwatchproxy/internal/miruro"
	"aniwatchproxy/internal/provider"
	"aniwatchproxy/internal/reanime"
	"aniwatchproxy/internal/titlematch"
)

//go:embed web/index.html
var indexHTML []byte

var (
	digitsRe = regexp.MustCompile(`^\d+$`)
	// No overall timeout (HLS segments stream until finished), but fail fast on
	// dead upstreams instead of hanging handlers forever.
	streamClient = &http.Client{Transport: &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          64,
		MaxIdleConnsPerHost:   16,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
	}}
)

type server struct {
	providers  map[string]provider.Provider
	hlsAllowed []string // empty = allow any host (HLS_ALLOWED_HOSTS unset)

	searchMu    sync.Mutex
	searchCache map[string]searchCacheEntry
}

const searchCacheTTL = 10 * time.Minute

type searchCacheEntry struct {
	page    provider.SearchPage
	expires time.Time
}

func searchCacheKey(name, q string, opts url.Values) string {
	return name + "|" + titlematch.Norm(q) + "|" + opts.Get("page") + "|" + opts.Get("per_page") + "|" + opts.Get("cursor")
}

func (s *server) getCachedSearch(key string) (provider.SearchPage, bool) {
	s.searchMu.Lock()
	defer s.searchMu.Unlock()
	e, ok := s.searchCache[key]
	if !ok || time.Now().After(e.expires) {
		return provider.SearchPage{}, false
	}
	return e.page, true
}

func (s *server) putCachedSearch(key string, page provider.SearchPage) {
	s.searchMu.Lock()
	defer s.searchMu.Unlock()
	if s.searchCache == nil {
		s.searchCache = map[string]searchCacheEntry{}
	}
	if len(s.searchCache) >= 500 {
		now := time.Now()
		for k, v := range s.searchCache {
			if now.After(v.expires) {
				delete(s.searchCache, k)
			}
		}
		if len(s.searchCache) >= 500 {
			s.searchCache = map[string]searchCacheEntry{}
		}
	}
	s.searchCache[key] = searchCacheEntry{page: page, expires: time.Now().Add(searchCacheTTL)}
}

// cachedSearch wraps a provider's Search with a 10-minute in-memory cache.
// Only successful pages are cached.
func (s *server) cachedSearch(ctx context.Context, name string, p provider.Provider, q string, opts url.Values) (provider.SearchPage, error) {
	key := searchCacheKey(name, q, opts)
	if page, ok := s.getCachedSearch(key); ok {
		return page, nil
	}
	page, err := p.Search(ctx, q, opts)
	if err != nil {
		return provider.SearchPage{}, err
	}
	s.putCachedSearch(key, page)
	return page, nil
}

func parseAllowedHosts() []string {
	raw := strings.TrimSpace(os.Getenv("HLS_ALLOWED_HOSTS"))
	if raw == "" {
		return nil
	}
	var out []string
	for _, part := range strings.Split(raw, ",") {
		if h := strings.ToLower(strings.TrimSpace(part)); h != "" {
			out = append(out, h)
		}
	}
	return out
}

func (s *server) hlsHostAllowed(host string) bool {
	if len(s.hlsAllowed) == 0 {
		return true
	}
	host = strings.ToLower(host)
	for _, h := range s.hlsAllowed {
		if host == h || strings.HasSuffix(host, "."+h) {
			return true
		}
	}
	return false
}

func New() http.Handler {
	s := &server{
		providers: map[string]provider.Provider{
			"aniwatch": aniwatch.NewProvider(),
			"aniyan":   aniyan.NewProvider(),
			"miruro":   miruro.NewProvider(),
			"reanime":  reanime.NewProvider(),
		},
		hlsAllowed:  parseAllowedHosts(),
		searchCache: map[string]searchCacheEntry{},
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", handleIndex)
	mux.HandleFunc("GET /index.html", handleIndex)
	mux.HandleFunc("GET /api/providers", s.handleProviders)
	mux.HandleFunc("GET /api/search", s.handleUnifiedSearch)
	mux.HandleFunc("GET /api/catalog", s.handleUnifiedCatalog)

	// Normalized, provider-selected surface.
	mux.HandleFunc("GET /api/{provider}/search", s.handleSearch)
	mux.HandleFunc("GET /api/{provider}/catalog", s.handleProviderCatalog)
	mux.HandleFunc("GET /api/{provider}/episodes/{id}", s.handleEpisodes)
	mux.HandleFunc("GET /api/{provider}/servers/{id}", s.handleServers)
	mux.HandleFunc("GET /api/{provider}/stream", s.handleStream)

	mux.HandleFunc("GET /api/hls", s.handleHLS)
	return withCORS(withRecover(mux))
}

// withRecover turns a handler panic into a JSON 500 instead of a dropped
// connection, and logs it once.
func withRecover(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				log.Printf("panic in %s %s: %v", r.Method, r.URL.Path, rec)
				writeErr(w, http.StatusInternalServerError, "internal server error")
			}
		}()
		next.ServeHTTP(w, r)
	})
}

func handleIndex(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(indexHTML)
}

func withCORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Range, Content-Type")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func (s *server) providerFor(w http.ResponseWriter, r *http.Request) (string, provider.Provider, bool) {
	name := strings.ToLower(r.PathValue("provider"))
	p, ok := s.providers[name]
	if !ok {
		writeErr(w, http.StatusNotFound, "unknown provider "+name+"; available: "+strings.Join(s.providerNames(), ", "))
		return "", nil, false
	}
	return name, p, true
}

func (s *server) providerNames() []string {
	names := make([]string, 0, len(s.providers))
	for n := range s.providers {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

func (s *server) handleProviders(w http.ResponseWriter, _ *http.Request) {
	names := s.providerNames()
	out := make([]provider.Info, 0, len(names))
	for _, n := range names {
		out = append(out, s.providers[n].Info())
	}
	writeJSON(w, http.StatusOK, map[string]any{"providers": out})
}

func (s *server) handleSearch(w http.ResponseWriter, r *http.Request) {
	name, p, ok := s.providerFor(w, r)
	if !ok {
		return
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" {
		writeErr(w, http.StatusBadRequest, "q is required")
		return
	}
	if len(q) > 200 {
		writeErr(w, http.StatusBadRequest, "q is too long (max 200 chars)")
		return
	}
	page, err := s.cachedSearch(r.Context(), name, p, q, r.URL.Query())
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"provider":   name,
		"query":      q,
		"results":    page.Results,
		"page":       page.Page,
		"perPage":    page.PerPage,
		"hasMore":    page.HasMore,
		"total":      page.Total,
		"totalPages": page.TotalPages,
		"nextCursor": page.NextCursor,
	})
}

type unifiedResult struct {
	Title           string                           `json:"title"`
	NormalizedTitle string                           `json:"normalizedTitle"`
	Image           string                           `json:"image,omitempty"`
	Format          string                           `json:"format,omitempty"`
	Status          string                           `json:"status,omitempty"`
	Year            int                              `json:"year,omitempty"`
	Episodes        int                              `json:"episodes,omitempty"`
	Description     string                           `json:"description,omitempty"`
	Genres          []string                         `json:"genres,omitempty"`
	Providers       map[string]provider.SearchResult `json:"providers"`

	score int // internal ranking for catalog results
}

// selectProviders returns provider names in stable order, optionally filtered
// by the comma-separated providers query parameter.
func (s *server) selectProviders(raw string) []string {
	names := s.providerNames()
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return names
	}
	want := map[string]bool{}
	for _, n := range strings.Split(raw, ",") {
		want[strings.ToLower(strings.TrimSpace(n))] = true
	}
	filtered := make([]string, 0, len(names))
	for _, n := range names {
		if want[n] {
			filtered = append(filtered, n)
		}
	}
	return filtered
}

// fetchPages runs one provider call per name in parallel and returns pages +
// per-provider error strings.
func (s *server) fetchPages(ctx context.Context, names []string, call func(ctx context.Context, name string, p provider.Provider) (provider.SearchPage, error)) (map[string]provider.SearchPage, map[string]string, bool) {
	type outcome struct {
		name string
		page provider.SearchPage
		err  error
	}
	ch := make(chan outcome, len(names))
	for _, n := range names {
		p := s.providers[n]
		go func(name string, p provider.Provider) {
			pg, err := call(ctx, name, p)
			ch <- outcome{name: name, page: pg, err: err}
		}(n, p)
	}
	pages := make(map[string]provider.SearchPage, len(names))
	errs := map[string]string{}
	hasMore := false
	for range names {
		o := <-ch
		if o.err != nil {
			errs[o.name] = o.err.Error()
			continue
		}
		pages[o.name] = o.page
		if o.page.HasMore {
			hasMore = true
		}
	}
	return pages, errs, hasMore
}

// buildUnified groups provider results by normalized title. q is the search
// query (empty for catalog requests); catalog results rank by provider
// coverage and list position instead of query relevance.
func buildUnified(q string, names []string, pages map[string]provider.SearchPage) []*unifiedResult {
	groups := map[string]*unifiedResult{}
	order := make([]string, 0)
	for _, name := range names {
		pg, ok := pages[name]
		if !ok {
			continue
		}
		for idx, r := range pg.Results {
			key := titlematch.Norm(r.Title)
			if key == "" {
				key = strings.ToLower(strings.TrimSpace(r.ID))
			}
			if key == "" {
				continue
			}
			g, exists := groups[key]
			if !exists {
				g = &unifiedResult{
					Title:           r.Title,
					NormalizedTitle: key,
					Image:           r.Image,
					Format:          r.Format,
					Status:          r.Status,
					Year:            r.Year,
					Episodes:        r.Episodes,
					Description:     r.Description,
					Genres:          r.Genres,
					Providers:       map[string]provider.SearchResult{},
				}
				groups[key] = g
				order = append(order, key)
			} else {
				if q != "" && titlematch.Rank(q, r.Title) > titlematch.Rank(q, g.Title) {
					g.Title = r.Title
				}
				if g.Image == "" {
					g.Image = r.Image
				}
				if g.Format == "" {
					g.Format = r.Format
				}
				if g.Status == "" {
					g.Status = r.Status
				}
				if g.Year == 0 {
					g.Year = r.Year
				}
				if g.Episodes == 0 {
					g.Episodes = r.Episodes
				}
				if g.Description == "" && r.Description != "" {
					g.Description = r.Description
				}
				if len(g.Genres) == 0 && len(r.Genres) > 0 {
					g.Genres = r.Genres
				}
			}
			g.score += len(pg.Results) - idx
			if _, dup := g.Providers[name]; !dup {
				g.Providers[name] = r
			}
		}
	}
	results := make([]*unifiedResult, 0, len(order))
	for _, key := range order {
		results = append(results, groups[key])
	}
	sort.SliceStable(results, func(i, j int) bool {
		if q != "" {
			ri, rj := titlematch.Rank(q, results[i].Title), titlematch.Rank(q, results[j].Title)
			if ri != rj {
				return ri > rj
			}
		} else if results[i].score != results[j].score {
			return results[i].score > results[j].score
		}
		if len(results[i].Providers) != len(results[j].Providers) {
			return len(results[i].Providers) > len(results[j].Providers)
		}
		return results[i].Title < results[j].Title
	})
	return results
}

func (s *server) cachedCatalog(ctx context.Context, name string, p provider.Provider, section string, opts url.Values) (provider.SearchPage, error) {
	key := "catalog|" + name + "|" + strings.ToLower(section) + "|" + opts.Get("page") + "|" + opts.Get("per_page")
	if page, ok := s.getCachedSearch(key); ok {
		return page, nil
	}
	page, err := p.Catalog(ctx, section, opts)
	if err != nil {
		return provider.SearchPage{}, err
	}
	s.putCachedSearch(key, page)
	return page, nil
}

// handleUnifiedSearch queries every provider in parallel and groups results
// that normalize to the same title, so one row shows which providers have it.
func (s *server) handleUnifiedSearch(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" {
		writeErr(w, http.StatusBadRequest, "q is required")
		return
	}
	if len(q) > 200 {
		writeErr(w, http.StatusBadRequest, "q is too long (max 200 chars)")
		return
	}
	opts := r.URL.Query()
	page, perPage := provider.PageOpts(opts, 50)
	names := s.selectProviders(opts.Get("providers"))
	if len(names) == 0 {
		writeErr(w, http.StatusBadRequest, "no known providers selected")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	pages, errs, hasMore := s.fetchPages(ctx, names, func(ctx context.Context, name string, p provider.Provider) (provider.SearchPage, error) {
		return s.cachedSearch(ctx, name, p, q, opts)
	})
	resp := map[string]any{
		"query":   q,
		"page":    page,
		"perPage": perPage,
		"results": buildUnified(q, names, pages),
		"hasMore": hasMore,
	}
	if len(errs) > 0 {
		resp["errors"] = errs
	}
	writeJSON(w, http.StatusOK, resp)
}

// handleUnifiedCatalog aggregates a catalog section (trending, popular,
// latest, upcoming) across providers, grouped by normalized title.
func (s *server) handleUnifiedCatalog(w http.ResponseWriter, r *http.Request) {
	opts := r.URL.Query()
	section := strings.ToLower(strings.TrimSpace(opts.Get("section")))
	if section == "" {
		section = "trending"
	}
	page, perPage := provider.PageOpts(opts, 50)
	names := s.selectProviders(opts.Get("providers"))
	if len(names) == 0 {
		writeErr(w, http.StatusBadRequest, "no known providers selected")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	pages, errs, hasMore := s.fetchPages(ctx, names, func(ctx context.Context, name string, p provider.Provider) (provider.SearchPage, error) {
		return s.cachedCatalog(ctx, name, p, section, opts)
	})
	resp := map[string]any{
		"section": section,
		"page":    page,
		"perPage": perPage,
		"results": buildUnified("", names, pages),
		"hasMore": hasMore,
	}
	if len(errs) > 0 {
		resp["errors"] = errs
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *server) handleProviderCatalog(w http.ResponseWriter, r *http.Request) {
	name, p, ok := s.providerFor(w, r)
	if !ok {
		return
	}
	section := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("section")))
	if section == "" {
		section = "trending"
	}
	page, err := s.cachedCatalog(r.Context(), name, p, section, r.URL.Query())
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"provider":   name,
		"section":    section,
		"results":    page.Results,
		"page":       page.Page,
		"perPage":    page.PerPage,
		"hasMore":    page.HasMore,
		"total":      page.Total,
		"totalPages": page.TotalPages,
	})
}

func (s *server) handleEpisodes(w http.ResponseWriter, r *http.Request) {
	name, p, ok := s.providerFor(w, r)
	if !ok {
		return
	}
	id := r.PathValue("id")
	if !digitsRe.MatchString(id) && name == "aniwatch" {
		writeErr(w, http.StatusBadRequest, "animeId must be numeric")
		return
	}
	episodes, err := p.Episodes(r.Context(), id, r.URL.Query())
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"provider": name, "animeId": id, "episodes": episodes})
}

func (s *server) handleServers(w http.ResponseWriter, r *http.Request) {
	name, p, ok := s.providerFor(w, r)
	if !ok {
		return
	}
	id := r.PathValue("id")
	if !digitsRe.MatchString(id) && name == "aniwatch" {
		writeErr(w, http.StatusBadRequest, "episodeId must be numeric")
		return
	}
	servers, err := p.Servers(r.Context(), id, r.URL.Query())
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"provider": name, "episodeId": id, "servers": servers})
}

func (s *server) handleStream(w http.ResponseWriter, r *http.Request) {
	name, p, ok := s.providerFor(w, r)
	if !ok {
		return
	}
	rawURL := r.URL.Query().Get("url")
	u, err := url.Parse(rawURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		writeErr(w, http.StatusBadRequest, "url must be http(s)")
		return
	}
	src := p.Stream(r.Context(), rawURL, r.URL.Query())
	writeJSON(w, http.StatusOK, struct {
		Provider string `json:"provider"`
		provider.Source
	}{Provider: name, Source: src})
}

// queryHeader validates an origin-only header value (scheme://host[:port]).
func queryHeader(r *http.Request, keys ...string) string {
	for _, k := range keys {
		raw := r.URL.Query().Get(k)
		if raw == "" {
			continue
		}
		if u, err := url.Parse(raw); err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" {
			return u.Scheme + "://" + u.Host
		}
	}
	return ""
}

func (s *server) handleHLS(w http.ResponseWriter, r *http.Request) {
	rawURL := r.URL.Query().Get("url")
	u, err := url.Parse(rawURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		writeErr(w, http.StatusBadRequest, "url must be http(s)")
		return
	}
	if !s.hlsHostAllowed(u.Hostname()) {
		writeErr(w, http.StatusForbidden, "host not allowed by HLS_ALLOWED_HOSTS")
		return
	}
	// Open proxy by default; set HLS_ALLOWED_HOSTS (comma-separated suffixes)
	// to restrict it before public exposure.
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, rawURL, nil)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	req.Header.Set("User-Agent", aniwatch.UserAgent)
	// ref/org let a provider pin the Referer/Origin its CDN expects (megaplay
	// buzz and miruro's vaults reject anything else); otherwise default to the
	// media host's own origin.
	hdrs := hls.Headers{
		Referer: queryHeader(r, "ref", "referer"),
		Origin:  queryHeader(r, "org", "origin"),
	}
	if hdrs.Referer != "" && !strings.HasSuffix(hdrs.Referer, "/") {
		hdrs.Referer += "/"
	}
	if hdrs.Referer == "" {
		hdrs.Referer = u.Scheme + "://" + u.Host + "/"
	}
	req.Header.Set("Referer", hdrs.Referer)
	if hdrs.Origin != "" {
		req.Header.Set("Origin", hdrs.Origin)
	}
	if rg := r.Header.Get("Range"); rg != "" {
		req.Header.Set("Range", rg)
	}
	resp, err := streamClient.Do(req)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	defer resp.Body.Close()

	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	isPlaylist := strings.Contains(ct, "mpegurl") || strings.HasSuffix(strings.ToLower(u.Path), ".m3u8")
	if isPlaylist {
		body, err := io.ReadAll(io.LimitReader(resp.Body, 5<<20))
		if err != nil {
			writeErr(w, http.StatusBadGateway, err.Error())
			return
		}
		if strings.HasPrefix(strings.TrimSpace(string(body)), "#EXTM3U") {
			w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(resp.StatusCode)
			_, _ = w.Write(hls.Rewrite(body, resp.Request.URL, hdrs))
			return
		}
		w.Header().Set("Content-Type", resp.Header.Get("Content-Type"))
		w.WriteHeader(resp.StatusCode)
		_, _ = w.Write(body)
		return
	}

	for _, h := range []string{"Content-Type", "Content-Length", "Accept-Ranges", "Content-Range", "Cache-Control"} {
		if v := resp.Header.Get(h); v != "" {
			w.Header().Set(h, v)
		}
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
}
