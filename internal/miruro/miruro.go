// Package miruro adapts miruro.to to the gateway's normalized provider API.
//
// Two upstream generations are supported:
//
//   - Catalog v1 (current): GET /api/v1/anime?anilist_id_in=…,
//     GET /api/v1/anime/{id}/episodes and
//     GET /api/v1/anime/{id}/episodes/{n}/play. Catalog bodies are gzip-compressed
//     JSON XORed with the ASCII key "miruro/catalog".
//   - Legacy (captured in miruro.to.har): GET /api/sources?id=…&n=… plus the
//     SvelteKit __data.json watch payload for the episode list.
//
// The catalog is tried first; the legacy endpoints are the fallback.
package miruro

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"aniwatchproxy/internal/anilist"
	"aniwatchproxy/internal/aniwatch"
	"aniwatchproxy/internal/aniyan"
	"aniwatchproxy/internal/cache"
	"aniwatchproxy/internal/httpx"
	"aniwatchproxy/internal/provider"
)

const (
	DefaultBase = "https://miruro.to"
	catalogKey  = "miruro/catalog"
	userAgent   = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/159.0.0.0 Safari/537.36"

	// Cloudflare 403s are cheap to detect but expensive to keep retrying, so
	// after breakerThreshold consecutive 403s the origin is skipped entirely
	// for breakerCooldown before the next probe.
	breakerThreshold = 3
	breakerCooldown  = 5 * time.Minute
)

type Client struct {
	Base      string
	HTTP      *http.Client
	Cookie    string
	UserAgent string
}

func NewClient() *Client {
	c := &Client{
		Base:      strings.TrimRight(os.Getenv("MIRURO_BASE"), "/"),
		HTTP:      httpx.Client(20 * time.Second),
		Cookie:    os.Getenv("MIRURO_COOKIE"),
		UserAgent: os.Getenv("MIRURO_UA"),
	}
	if c.Base == "" {
		c.Base = DefaultBase
	}
	if c.UserAgent == "" {
		c.UserAgent = userAgent
	}
	return c
}

// Provider adapts Client to provider.Provider. When the miruro API itself is
// unreachable (Cloudflare 403 on datacenter IPs), it degrades gracefully:
// search/episodes come from AniList GraphQL and servers come from other
// gateway providers matched by title (see fallback.go).
type Provider struct {
	C *Client

	mu      sync.RWMutex
	titles  map[string]string
	aliases map[string][]string

	// hostQuery holds per-host HLS query params mandated by a provider's
	// play config (miruro "bee": skip token). Populated from play responses
	// and consumed by Stream when resolving the matching URLs.
	hostQuery map[string]url.Values

	matches       *cache.Cache[fallbackMatch]
	fallbackCache *cache.Cache[[]provider.Server]

	// Circuit breaker state for the miruro origin (see get).
	breakerMu       sync.Mutex
	consecutive403s int
	deadUntil       time.Time
	probing         bool // half-open probe in flight after cooldown

	aw fallbackProvider
	an fallbackProvider
	al *anilist.Provider
}

func NewProvider() *Provider {
	return &Provider{
		C:             NewClient(),
		titles:        map[string]string{},
		aliases:       map[string][]string{},
		hostQuery:     map[string]url.Values{},
		matches:       cache.New[fallbackMatch](1000, fallbackTTL),
		fallbackCache: cache.New[[]provider.Server](500, fallbackTTL),
		aw:            aniwatch.NewProvider(),
		an:            aniyan.NewProvider(),
	}
}

// rememberQuery records the query params a play config mandates for a host.
func (p *Provider) rememberQuery(host string, params url.Values) {
	if host == "" || len(params) == 0 {
		return
	}
	cp := url.Values{}
	for k, vs := range params {
		cp[k] = append([]string(nil), vs...)
	}
	p.mu.Lock()
	if p.hostQuery == nil {
		p.hostQuery = map[string]url.Values{}
	}
	p.hostQuery[strings.ToLower(host)] = cp
	p.mu.Unlock()
}

func (p *Provider) queryForHost(host string) url.Values {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.hostQuery[strings.ToLower(host)]
}

func (p *Provider) Info() provider.Info {
	return provider.Info{
		Name:         "miruro",
		Capabilities: []string{"search", "catalog", "episodes", "servers", "hls", "mp4", "sub", "dub", "multi-provider", "quality-variants", "anilist-fallback"},
	}
}

// Search tries the miruro catalog first; when miruro is blocked it falls back
// to AniList GraphQL (same AniList-keyed IDs miruro uses).
func (p *Provider) Search(ctx context.Context, query string, opts url.Values) (provider.SearchPage, error) {
	query = strings.TrimSpace(query)
	page, perPage := provider.PageOpts(opts, 50)
	if query == "" {
		return provider.SearchPage{Results: []provider.SearchResult{}, Page: page, PerPage: perPage}, nil
	}
	res, err := p.catalogSearch(ctx, query, opts)
	if err == nil {
		for _, r := range res.Results {
			p.rememberTitles(r.ID, append([]string{r.Title}, r.Aliases...)...)
		}
		return res, nil
	}
	fb, ferr := p.anilistSearch(ctx, query, page, perPage)
	if ferr == nil {
		for _, r := range fb.Results {
			p.rememberTitles(r.ID, append([]string{r.Title}, r.Aliases...)...)
		}
		return fb, nil
	}
	return provider.SearchPage{}, fmt.Errorf("%v (anilist fallback: %v)", err, ferr)
}

// catalogSearch uses the catalog v1 listing with a q filter (limit 15 is the
// site's own page size; the API rejects parameters it does not use). Paging
// uses the API's cursor, passed through as opts["cursor"].
func (p *Provider) catalogSearch(ctx context.Context, query string, opts url.Values) (provider.SearchPage, error) {
	page, perPage := provider.PageOpts(opts, 50)
	q := url.Values{"q": {query}, "limit": {"15"}, "is_adult": {"false"}}
	if cursor := opts.Get("cursor"); cursor != "" {
		q.Set("cursor", cursor)
	}
	body, err := p.get(ctx, "/api/v1/anime", q)
	if err != nil {
		return provider.SearchPage{}, err
	}
	decoded, err := decodeCatalog(body)
	if err != nil {
		return provider.SearchPage{}, err
	}
	res, err := parseCatalogSearch(decoded)
	if err != nil {
		return provider.SearchPage{}, err
	}
	res.Page, res.PerPage = page, perPage
	return res, nil
}

func parseCatalogSearch(body []byte) (provider.SearchPage, error) {
	var resp struct {
		Data []struct {
			ID            string          `json:"id"`
			Title         json.RawMessage `json:"title"`
			TitleEnglish  string          `json:"title_english"`
			TitleRomaji   string          `json:"title_romaji"`
			CoverImage    json.RawMessage `json:"cover_image"`
			CoverURL      string          `json:"cover_url"`
			Format        string          `json:"format"`
			Status        string          `json:"status"`
			Description   string          `json:"description"`
			Genres        []string        `json:"genres"`
			SeasonYear    int             `json:"season_year"`
			Year          int             `json:"year"`
			EpisodeCount  int             `json:"episode_count"`
			EpisodeCounts struct {
				Sub int `json:"sub"`
				Dub int `json:"dub"`
			} `json:"episode_counts"`
		} `json:"data"`
		HasMore    bool   `json:"has_more"`
		NextCursor string `json:"next_cursor"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return provider.SearchPage{}, fmt.Errorf("miruro: search: %w", err)
	}
	out := make([]provider.SearchResult, 0, len(resp.Data))
	for _, item := range resp.Data {
		if item.ID == "" {
			continue
		}
		title := rawTitle(item.Title)
		if title == "" {
			title = item.TitleEnglish
		}
		if title == "" {
			title = item.TitleRomaji
		}
		titleCandidates := rawTitles(item.Title)
		titleCandidates = append(titleCandidates, item.TitleEnglish, item.TitleRomaji)
		aliases := provider.Aliases(title, titleCandidates...)
		image := rawCover(item.CoverImage)
		if image == "" {
			image = item.CoverURL
		}
		eps := item.EpisodeCount
		if eps == 0 {
			eps = item.EpisodeCounts.Sub
			if item.EpisodeCounts.Dub > eps {
				eps = item.EpisodeCounts.Dub
			}
		}
		year := item.SeasonYear
		if year == 0 {
			year = item.Year
		}
		out = append(out, provider.SearchResult{
			ID:          item.ID,
			Title:       title,
			Aliases:     aliases,
			URL:         pBaseWatch + item.ID,
			Image:       image,
			Format:      item.Format,
			Status:      item.Status,
			Year:        year,
			Episodes:    eps,
			Description: item.Description,
			Genres:      item.Genres,
		})
	}
	return provider.SearchPage{
		Results:    out,
		Page:       1,
		PerPage:    len(out),
		HasMore:    resp.HasMore,
		NextCursor: resp.NextCursor,
	}, nil
}

const pBaseWatch = "https://miruro.to/watch/"

func rawTitle(raw json.RawMessage) string {
	for _, t := range rawTitles(raw) {
		if t != "" {
			return t
		}
	}
	return ""
}

func rawTitles(raw json.RawMessage) []string {
	if len(raw) == 0 {
		return nil
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return []string{s}
	}
	var o struct {
		English       string `json:"english"`
		Romaji        string `json:"romaji"`
		UserPreferred string `json:"user_preferred"`
		Native        string `json:"native"`
	}
	if json.Unmarshal(raw, &o) == nil {
		return []string{o.English, o.UserPreferred, o.Romaji, o.Native}
	}
	return nil
}

func rawCover(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var o struct {
		Large      string `json:"large"`
		ExtraLarge string `json:"extra_large"`
		Medium     string `json:"medium"`
	}
	if json.Unmarshal(raw, &o) == nil {
		for _, v := range []string{o.ExtraLarge, o.Large, o.Medium} {
			if v != "" {
				return v
			}
		}
	}
	return ""
}

// errOriginDead is returned while the circuit breaker considers miruro.to
// unreachable; it never propagates to callers (each entry point falls back).
var errOriginDead = errors.New("miruro: origin marked unreachable (circuit breaker)")

// originAlive reports whether the breaker lets a live call through. Once the
// cooldown elapses it admits exactly one half-open probe; concurrent callers
// stay fast-failed until the probe reports a result.
func (p *Provider) originAlive() bool {
	p.breakerMu.Lock()
	defer p.breakerMu.Unlock()
	if p.deadUntil.IsZero() {
		return true
	}
	if time.Now().Before(p.deadUntil) {
		return false
	}
	if p.probing {
		return false
	}
	p.probing = true
	return true
}

// markResult updates the breaker after a live miruro call: 403s accumulate
// toward the threshold, anything else (success or non-403 failure) resets it.
func (p *Provider) markResult(status int) {
	p.breakerMu.Lock()
	defer p.breakerMu.Unlock()
	p.probing = false
	if status == http.StatusForbidden {
		p.consecutive403s++
		if p.consecutive403s >= breakerThreshold {
			p.deadUntil = time.Now().Add(breakerCooldown)
		}
		return
	}
	p.consecutive403s = 0
	p.deadUntil = time.Time{}
}

func (p *Provider) get(ctx context.Context, path string, query url.Values) ([]byte, error) {
	if !p.originAlive() {
		return nil, errOriginDead
	}
	u := p.C.Base + path
	if len(query) > 0 {
		u += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		p.markResult(0)
		return nil, err
	}
	// Header set mirrors the browser capture in miruro.to.har; Cloudflare
	// challenges anything that doesn't look like the site's own frontend.
	req.Header.Set("User-Agent", p.C.UserAgent)
	req.Header.Set("Accept", "*/*")
	req.Header.Set("Accept-Language", "en-US,en;q=0.8")
	req.Header.Set("Referer", p.C.Base+"/")
	req.Header.Set("sec-ch-ua", `"Brave";v="159", "Not/A)Brand";v="8", "Chromium";v="159"`)
	req.Header.Set("sec-ch-ua-mobile", "?0")
	req.Header.Set("sec-ch-ua-platform", `"Windows"`)
	req.Header.Set("sec-fetch-dest", "empty")
	req.Header.Set("sec-fetch-mode", "cors")
	req.Header.Set("sec-fetch-site", "same-origin")
	req.Header.Set("sec-gpc", "1")
	req.Header.Set("priority", "u=1, i")
	if p.C.Cookie != "" {
		req.Header.Set("Cookie", p.C.Cookie)
	}
	resp, err := p.C.HTTP.Do(req)
	if err != nil {
		p.markResult(0)
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		p.markResult(0)
		return nil, err
	}
	p.markResult(resp.StatusCode)
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("miruro %s: %s", path, provider.UpstreamError(resp.StatusCode, resp.Header.Get("Content-Type"), body))
	}
	return body, nil
}

// decodeCatalog reverses the catalog encoding: XOR with catalogKey, then gunzip.
// Plain JSON bodies (the legacy endpoints) pass through untouched.
func decodeCatalog(body []byte) ([]byte, error) {
	trim := bytes.TrimSpace(body)
	if len(trim) > 0 && (trim[0] == '{' || trim[0] == '[') {
		return trim, nil
	}
	unmasked := make([]byte, len(body))
	for i, b := range body {
		unmasked[i] = b ^ catalogKey[i%len(catalogKey)]
	}
	if len(unmasked) >= 2 && unmasked[0] == 0x1f && unmasked[1] == 0x8b {
		zr, err := gzip.NewReader(bytes.NewReader(unmasked))
		if err != nil {
			return nil, fmt.Errorf("miruro: gunzip: %w", err)
		}
		defer zr.Close()
		out, err := io.ReadAll(io.LimitReader(zr, 16<<20))
		if err != nil {
			return nil, fmt.Errorf("miruro: gunzip: %w", err)
		}
		return out, nil
	}
	return unmasked, nil
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func (p *Provider) Episodes(ctx context.Context, animeID string, opts url.Values) ([]provider.Episode, error) {
	id := strings.TrimSpace(animeID)
	if id == "" {
		return nil, errors.New("miruro: animeId is required")
	}
	eps, err := p.episodesUpstream(ctx, id, opts)
	if err == nil {
		return eps, nil
	}
	// Miruro unreachable: for numeric AniList ids, use a matching provider's
	// episode list (real titles) when one is found, else AniList's count.
	if isDigits(id) {
		if titles := p.titlesFor(ctx, id); len(titles) > 0 {
			if fbEps, ok := p.fallbackEpisodes(ctx, id, titles); ok {
				out := make([]provider.Episode, 0, len(fbEps))
				for _, e := range fbEps {
					out = append(out, provider.Episode{
						Number: e.Number,
						ID:     id + ":" + strconv.Itoa(e.Number),
						Title:  e.Title,
						URL:    e.URL,
					})
				}
				return out, nil
			}
		}
		if meta, merr := p.anilistByID(ctx, id); merr == nil && meta.Episodes > 0 {
			p.rememberTitles(id, meta.Titles()...)
			out := make([]provider.Episode, 0, meta.Episodes)
			for n := 1; n <= meta.Episodes; n++ {
				out = append(out, provider.Episode{
					Number: n,
					ID:     id + ":" + strconv.Itoa(n),
					Title:  "Episode " + strconv.Itoa(n),
				})
			}
			return out, nil
		}
	}
	return nil, err
}

func (p *Provider) episodesUpstream(ctx context.Context, id string, opts url.Values) ([]provider.Episode, error) {
	if isDigits(id) {
		mid, err := p.resolveAniListID(ctx, id)
		if err != nil {
			return nil, err
		}
		id = mid
	}
	eps, err := p.catalogEpisodes(ctx, id)
	if err == nil {
		return eps, nil
	}
	// Legacy fallback needs the watch-page slug; it is optional.
	if slug := strings.TrimSpace(opts.Get("slug")); slug != "" {
		if leps, lerr := p.legacyEpisodes(ctx, id, slug); lerr == nil {
			return leps, nil
		}
	}
	return nil, err
}

func (p *Provider) resolveAniListID(ctx context.Context, anilistID string) (string, error) {
	q := url.Values{"anilist_id_in": {anilistID}, "limit": {"100"}}
	body, err := p.get(ctx, "/api/v1/anime", q)
	if err != nil {
		return "", err
	}
	decoded, err := decodeCatalog(body)
	if err != nil {
		return "", err
	}
	var resp struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(decoded, &resp); err != nil {
		return "", fmt.Errorf("miruro: anime lookup: %w", err)
	}
	if len(resp.Data) == 0 || resp.Data[0].ID == "" {
		return "", fmt.Errorf("miruro: no title for anilist id %s", anilistID)
	}
	return resp.Data[0].ID, nil
}

func (p *Provider) catalogEpisodes(ctx context.Context, animeID string) ([]provider.Episode, error) {
	body, err := p.get(ctx, "/api/v1/anime/"+url.PathEscape(animeID)+"/episodes", nil)
	if err != nil {
		return nil, err
	}
	decoded, err := decodeCatalog(body)
	if err != nil {
		return nil, err
	}
	var resp struct {
		Data []struct {
			Number float64 `json:"episode_number"`
			Title  string  `json:"title"`
			Kind   string  `json:"kind"`
		} `json:"data"`
	}
	if err := json.Unmarshal(decoded, &resp); err != nil {
		return nil, fmt.Errorf("miruro: episodes: %w", err)
	}
	out := make([]provider.Episode, 0, len(resp.Data))
	for _, e := range resp.Data {
		if e.Kind != "" && !strings.EqualFold(e.Kind, "regular") {
			continue // skip specials (numbered 20001+)
		}
		n := int(math.Round(e.Number))
		out = append(out, provider.Episode{
			Number: n,
			ID:     animeID + ":" + strconv.Itoa(n),
			Title:  e.Title,
		})
	}
	return out, nil
}

func (p *Provider) legacyEpisodes(ctx context.Context, animeID, slug string) ([]provider.Episode, error) {
	q := url.Values{"ep": {"1"}}
	body, err := p.get(ctx, "/watch/"+url.PathEscape(animeID)+"/"+url.PathEscape(slug)+"/__data.json", q)
	if err != nil {
		return nil, err
	}
	return parseSvelteEpisodes(body, animeID)
}

// splitEpisodeID splits "<animeId>:<number>" on the last colon (miruro ids
// themselves never contain one, but splitting last is safer).
func splitEpisodeID(episodeID string) (string, string, bool) {
	i := strings.LastIndex(episodeID, ":")
	if i <= 0 || i == len(episodeID)-1 {
		return "", "", false
	}
	return episodeID[:i], episodeID[i+1:], true
}

func (p *Provider) Servers(ctx context.Context, episodeID string, _ url.Values) ([]provider.Server, error) {
	episodeID = strings.TrimSpace(episodeID)
	id, n, ok := splitEpisodeID(episodeID)
	if !ok {
		return nil, errors.New("miruro: episodeId must be <animeId>:<episodeNumber>")
	}
	body, err := p.fetchPlay(ctx, id, n)
	if err == nil {
		servers, perr := parsePlayConfig(body, func(name string, params url.Values, urls []string) {
			// Remember params per provider host so Stream can attach them
			// when the frontend resolves one of these URLs later.
			for _, s := range urls {
				if u, uerr := url.Parse(s); uerr == nil && u.Host != "" {
					p.rememberQuery(u.Hostname(), params)
				}
			}
		})
		if perr != nil {
			return nil, perr
		}
		return servers, nil
	}
	// Miruro unreachable: fall back to other gateway providers matched by title.
	if cached, ok := p.cachedFallback(episodeID); ok {
		return cached, nil
	}
	titles := p.titlesFor(ctx, id)
	if len(titles) == 0 {
		return nil, err
	}
	servers, ferr := p.fallbackServers(ctx, id, titles, n)
	if ferr == nil && len(servers) > 0 {
		p.storeFallback(episodeID, servers)
		return servers, nil
	}
	if ferr == nil {
		ferr = errors.New("no matching servers")
	}
	return nil, fmt.Errorf("%w (cross-provider fallback for %q: %v)", err, titles[0], ferr)
}

func (p *Provider) fetchPlay(ctx context.Context, animeID, n string) ([]byte, error) {
	var playErr error
	body, err := p.get(ctx, "/api/v1/anime/"+url.PathEscape(animeID)+"/episodes/"+url.PathEscape(n)+"/play", nil)
	if err != nil {
		playErr = err
	} else {
		decoded, derr := decodeCatalog(body)
		if derr != nil {
			playErr = derr
		} else if _, perr := parsePlay(decoded); perr != nil {
			playErr = perr
		} else {
			return decoded, nil
		}
	}
	if errors.Is(playErr, errOriginDead) {
		return nil, playErr
	}
	// Legacy endpoint from miruro.to.har.
	legacy, lerr := p.get(ctx, "/api/sources", url.Values{"id": {animeID}, "n": {n}})
	if lerr != nil {
		return nil, fmt.Errorf("%v (legacy fallback: %v)", playErr, lerr)
	}
	return legacy, nil
}

type playResponse struct {
	Tracks []struct {
		Track     string `json:"track"`
		Providers []struct {
			Provider string `json:"provider"`
			Servers  []struct {
				Server  string            `json:"server"`
				Headers map[string]string `json:"headers"`
				Embed   json.RawMessage   `json:"embed"`
				Streams []struct {
					URL     string          `json:"url"`
					Format  string          `json:"format"`
					Quality string          `json:"quality"`
					Embed   json.RawMessage `json:"embed"`
				} `json:"streams"`
			} `json:"servers"`
		} `json:"providers"`
	} `json:"tracks"`
	Config map[string]struct {
		// HLS mirrors miruro's per-provider player config
		// ("hls": {"query": {"enabled": true, "params": {...}}} from the
		// play response): when enabled, params must accompany every media
		// request for that provider's hosts because relative URIs inside
		// its playlists resolve without the master URL's query string.
		HLS struct {
			Query struct {
				Enabled bool           `json:"enabled"`
				Raw     map[string]any `json:"params"`
			} `json:"query"`
		} `json:"hls"`
	} `json:"config"`
}

// embedURL accepts either `"embed": "https://…"` or `"embed": {"url": "…"}`.
func embedURL(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var o struct {
		URL string `json:"url"`
	}
	if json.Unmarshal(raw, &o) == nil {
		return o.URL
	}
	return ""
}

func normalizeTrack(track string) string {
	switch strings.ToLower(track) {
	case "dub":
		return "dub"
	case "sub", "ssub":
		return "sub"
	default:
		return strings.ToLower(track)
	}
}

func parsePlay(body []byte) ([]provider.Server, error) {
	return parsePlayConfig(body, nil)
}

// parsePlayConfig also records, per provider name, the query params its
// config mandates for HLS media requests along with that provider's stream
// URLs. record is called only for providers whose params are enabled and
// non-empty.
func parsePlayConfig(body []byte, record func(providerName string, params url.Values, urls []string)) ([]provider.Server, error) {
	var resp playResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("miruro: play: %w", err)
	}
	if len(resp.Tracks) == 0 {
		return nil, errors.New("miruro: play response has no tracks")
	}
	if record != nil {
		providerURLs := map[string][]string{}
		for _, t := range resp.Tracks {
			for _, prov := range t.Providers {
				for _, srv := range prov.Servers {
					for _, st := range srv.Streams {
						if st.URL != "" {
							providerURLs[prov.Provider] = append(providerURLs[prov.Provider], st.URL)
						}
					}
				}
			}
		}
		for name, cfg := range resp.Config {
			if !cfg.HLS.Query.Enabled || len(cfg.HLS.Query.Raw) == 0 {
				continue
			}
			params := url.Values{}
			for k, v := range cfg.HLS.Query.Raw {
				switch tv := v.(type) {
				case string:
					if tv != "" {
						params.Set(k, tv)
					}
				case float64:
					params.Set(k, strconv.FormatFloat(tv, 'f', -1, 64))
				}
			}
			if len(params) > 0 {
				record(name, params, providerURLs[name])
			}
		}
	}
	seen := map[string]bool{}
	out := make([]provider.Server, 0)
	add := func(s provider.Server) {
		key := s.Type + "|" + s.URL
		if s.URL == "" || seen[key] {
			return
		}
		seen[key] = true
		out = append(out, s)
	}
	for _, t := range resp.Tracks {
		typ := normalizeTrack(t.Track)
		for _, prov := range t.Providers {
			for _, srv := range prov.Servers {
				headers := map[string]string{}
				for k, v := range srv.Headers {
					if k != "" && v != "" {
						headers[k] = v
					}
				}
				name := strings.TrimSpace(prov.Provider + " · " + srv.Server)
				added := false
				for _, st := range srv.Streams {
					if st.URL != "" {
						add(provider.Server{Type: typ, Track: t.Track, Name: name, URL: st.URL, Headers: headers})
						added = true
					}
				}
				if !added {
					emb := embedURL(srv.Embed)
					if emb == "" {
						for _, st := range srv.Streams {
							if e := embedURL(st.Embed); e != "" {
								emb = e
								break
							}
						}
					}
					if emb != "" {
						add(provider.Server{Type: typ, Track: t.Track, Name: name, URL: emb, Headers: headers})
					}
				}
			}
		}
	}
	if len(out) == 0 {
		return nil, errors.New("miruro: play response has no servers")
	}
	return out, nil
}

// Stream handles miruro server entries. Miruro hands out direct stream URLs
// plus the headers their CDNs want; embed URLs are delegated to the aniwatch
// resolver (megaplay, vidmoly, …).
func (p *Provider) Stream(ctx context.Context, rawURL string, opts url.Values) provider.Source {
	out := provider.Source{Embed: rawURL, Type: "embed"}
	u, err := url.Parse(rawURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		out.Error = "invalid url"
		return out
	}
	headers := map[string]string{}
	for _, pair := range [][2]string{{"referer", "Referer"}, {"ref", "Referer"}, {"origin", "Origin"}, {"org", "Origin"}} {
		if v := opts.Get(pair[0]); v != "" {
			if hu, herr := url.Parse(v); herr == nil && (hu.Scheme == "http" || hu.Scheme == "https") && hu.Host != "" {
				headers[pair[1]] = v
			}
		}
	}
	lowerPath := strings.ToLower(u.Path)
	switch {
	case strings.Contains(lowerPath, ".m3u8"):
		out.Source, out.Type = rawURL, "hls"
		if len(headers) > 0 {
			out.Headers = headers
		}
		if q := p.queryForHost(u.Hostname()); len(q) > 0 {
			out.Query = q
		}
		return out
	case strings.Contains(lowerPath, ".mp4"):
		out.Source, out.Type = rawURL, "mp4"
		if len(headers) > 0 {
			out.Headers = headers
		}
		return out
	}
	// Unknown direct host: delegate embed hosts to the shared resolver.
	switch strings.ToLower(u.Hostname()) {
	case "megaplay.su", "www.megaplay.su", "kisskh.megaplay.su", "megaplay.buzz", "www.megaplay.buzz",
		"vidtube.site", "www.vidtube.site", "gogoanime.me.uk", "www.gogoanime.me.uk", "vidmoly.org", "www.vidmoly.org":
		src := aniwatch.ResolveSource(ctx, rawURL)
		res := provider.Source{Source: src.Source, Type: src.Type, Embed: src.Embed, Error: src.Error}
		if src.Referer != "" {
			res.Headers = map[string]string{"Referer": src.Referer}
		}
		for _, t := range src.Tracks {
			res.Tracks = append(res.Tracks, provider.Track{File: t.File, Label: t.Label, Kind: t.Kind, Default: t.Default})
		}
		return res
	}
	// Unknown host: let the caller fall back to an iframe embed.
	return out
}

// ---------- SvelteKit __data.json (legacy episode list) ----------

// parseSvelteEpisodes decodes SvelteKit's streamed devalue payload: the first
// line holds nodes with index references into each node's data array, and
// ["Promise", id] references resolve from later {"type":"chunk","id":id} lines.
func parseSvelteEpisodes(body []byte, animeID string) ([]provider.Episode, error) {
	lines := bytes.Split(body, []byte("\n"))
	var root struct {
		Nodes []struct {
			Type string `json:"type"`
			Data []any  `json:"data"`
		} `json:"nodes"`
	}
	first := true
	for _, line := range lines {
		line = bytes.TrimSpace(line)
		if len(line) == 0 {
			continue
		}
		if first {
			if err := json.Unmarshal(line, &root); err != nil {
				return nil, fmt.Errorf("miruro: __data.json: %w", err)
			}
			first = false
		}
	}
	chunks := map[int][]any{}
	for _, line := range lines {
		line = bytes.TrimSpace(line)
		if len(line) == 0 || bytes.HasPrefix(line, []byte(`{"type":"data"`)) {
			continue
		}
		var ch struct {
			Type string `json:"type"`
			ID   int    `json:"id"`
			Data []any  `json:"data"`
		}
		if json.Unmarshal(line, &ch) == nil && ch.Type == "chunk" {
			chunks[ch.ID] = ch.Data
		}
	}
	for _, n := range root.Nodes {
		if n.Type != "data" || len(n.Data) == 0 {
			continue
		}
		rootVal := resolveValue(n.Data[0], n.Data, chunks, 0)
		page, ok := rootVal.(map[string]any)
		if !ok {
			continue
		}
		ed, ok := page["episodesData"]
		if !ok {
			continue
		}
		obj, ok := ed.(map[string]any)
		if !ok {
			continue
		}
		arr, ok := obj["episodes"].([]any)
		if !ok {
			continue
		}
		out := make([]provider.Episode, 0, len(arr))
		for _, item := range arr {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			num := toInt(m["number"])
			title, _ := m["title"].(string)
			out = append(out, provider.Episode{Number: num, ID: animeID + ":" + strconv.Itoa(num), Title: title})
		}
		return out, nil
	}
	return nil, errors.New("miruro: episodesData not found in __data.json")
}

// resolveValue resolves a container (map/array) whose members are slots; a
// literal (string/number/bool/null) is returned unchanged.
func resolveValue(v any, data []any, chunks map[int][]any, depth int) any {
	if depth > 100 {
		return nil
	}
	switch t := v.(type) {
	case []any:
		if len(t) == 2 {
			if s, ok := t[0].(string); ok && s == "Promise" {
				id := toInt(resolveSlot(t[1], data, chunks, depth+1))
				if cd, ok := chunks[id]; ok && len(cd) > 0 {
					return resolveValue(cd[0], cd, chunks, depth+1)
				}
				return nil
			}
		}
		out := make([]any, len(t))
		for i := range t {
			out[i] = resolveSlot(t[i], data, chunks, depth+1)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, val := range t {
			out[k] = resolveSlot(val, data, chunks, depth+1)
		}
		return out
	default:
		return v
	}
}

// resolveSlot resolves one slot of a flattened data array: a non-negative
// integer indexes data, anything else is already a value.
func resolveSlot(v any, data []any, chunks map[int][]any, depth int) any {
	if depth > 100 {
		return nil
	}
	if idx, ok := v.(float64); ok {
		i := int(idx)
		if i < 0 || i >= len(data) {
			return nil
		}
		return resolveValue(data[i], data, chunks, depth+1)
	}
	return resolveValue(v, data, chunks, depth+1)
}

func toInt(v any) int {
	switch t := v.(type) {
	case float64:
		return int(math.Round(t))
	case int:
		return t
	case json.Number:
		n, _ := t.Int64()
		return int(n)
	case string:
		n, _ := strconv.Atoi(t)
		return n
	default:
		return 0
	}
}
