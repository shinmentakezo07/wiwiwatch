package aniwatch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"aniwatchproxy/internal/provider"
	"aniwatchproxy/internal/titlematch"
)

// Provider adapts the aniwatchtv.ro client to the gateway's normalized API.
type Provider struct{}

func NewProvider() *Provider { return &Provider{} }

func (p *Provider) Info() provider.Info {
	return provider.Info{
		Name:         "aniwatch",
		Capabilities: []string{"search", "catalog", "episodes", "servers", "resolve", "sub", "dub", "hls", "mp4", "iframe-fallback"},
	}
}

const siteBase = "https://aniwatchtv.ro"

var (
	suggestAnchorRe   = regexp.MustCompile(`(?is)<a\b([^>]*\bclass\s*=\s*"[^"]*\bnav-item\b[^"]*"[^>]*)>(.*?)</a>`)
	suggestTitleRe    = regexp.MustCompile(`(?is)<h3[^>]*>(.*?)</h3>`)
	tagRe             = regexp.MustCompile(`(?s)<[^>]+>`)
	animeIDRe         = regexp.MustCompile(`data-animeid="(\d+)"`)
	episodeAnimeIDRe  = regexp.MustCompile(`data-anime-id="(\d+)"`)
	animeTitleRe      = regexp.MustCompile(`(?is)<h2[^>]*class="[^"]*film-name[^"]*"[^>]*>(.*?)</h2>`)
	animePosterRe     = regexp.MustCompile(`(?is)<div class="anisc-poster">.*?<img[^>]+src="([^"]+)"`)
	animeStatusRe     = regexp.MustCompile(`(?is)item-head">Status:</span>\s*<span class="name">([^<]+)</span>`)
	animeOverviewRe   = regexp.MustCompile(`(?is)item-head">Overview:</span>\s*<div class="text">(.*?)</div>`)
	animeGenresRe     = regexp.MustCompile(`(?is)item-head">Genres:</span>(.*?)</div>`)
	anchorTextRe      = regexp.MustCompile(`(?is)<a[^>]*>(.*?)</a>`)
	episodeSlugRe     = regexp.MustCompile(`(?i)-episode-\d+$`)
	wpEpisodeSuffixRe = regexp.MustCompile(`(?i)\s+Episode\s+\d+\s*$`)
)

// ---------- search ----------

type wpSearchItem struct {
	ID    int    `json:"id"`
	Title string `json:"title"`
	URL   string `json:"url"`
}

// Search uses the site's WordPress search API, which returns paginated episode
// posts. Episode URLs are mapped back to their anime (slug → anime page) and
// enriched with poster/status/episode count. If that API fails it falls back
// to the suggestion endpoint (top 5, page 1 only).
func (p *Provider) Search(ctx context.Context, query string, opts url.Values) (provider.SearchPage, error) {
	query = strings.TrimSpace(query)
	page, perPage := provider.PageOpts(opts, 24)
	if query == "" {
		return provider.SearchPage{Results: []provider.SearchResult{}, Page: page, PerPage: perPage}, nil
	}
	res, err := p.wpSearch(ctx, query, page, perPage)
	if err == nil {
		return res, nil
	}
	sug, serr := p.suggestionSearch(ctx, query, page, perPage)
	if serr == nil {
		return sug, nil
	}
	return provider.SearchPage{}, fmt.Errorf("%v (suggestions fallback: %v)", err, serr)
}

func (p *Provider) wpSearch(ctx context.Context, query string, page, perPage int) (provider.SearchPage, error) {
	// Episode posts repeat per anime (e.g. 12 episodes of one show), so fetch a
	// wider slice and collapse them by anime slug before enriching.
	wpPerPage := perPage * 3
	if wpPerPage < perPage {
		wpPerPage = perPage
	}
	if wpPerPage > 100 {
		wpPerPage = 100
	}
	u := fmt.Sprintf("%s/wp-json/wp/v2/search?search=%s&per_page=%d&page=%d",
		siteBase, url.QueryEscape(query), wpPerPage, page)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return provider.SearchPage{}, err
	}
	req.Header.Set("User-Agent", UserAgent)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Referer", Referer)
	resp, err := apiClient.Do(req)
	if err != nil {
		return provider.SearchPage{}, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return provider.SearchPage{}, err
	}
	if resp.StatusCode != http.StatusOK {
		return provider.SearchPage{}, fmt.Errorf("aniwatch search: HTTP %d", resp.StatusCode)
	}
	var items []wpSearchItem
	if err := json.Unmarshal(body, &items); err != nil {
		return provider.SearchPage{}, fmt.Errorf("aniwatch search: %w", err)
	}
	totalPages, _ := strconv.Atoi(resp.Header.Get("X-WP-TotalPages"))

	// Collapse episode posts to unique anime slugs before enriching.
	type slugItem struct {
		slug string
		item wpSearchItem
	}
	unique := make([]slugItem, 0, len(items))
	seenSlug := map[string]bool{}
	for _, it := range items {
		slug := animeSlugFromEpisodeURL(it.URL)
		if slug == "" || seenSlug[slug] {
			continue
		}
		seenSlug[slug] = true
		unique = append(unique, slugItem{slug: slug, item: it})
	}
	if len(unique) > perPage {
		unique = unique[:perPage]
	}

	// Map each anime slug to its anime page and fetch metadata concurrently.
	type slot struct {
		res provider.SearchResult
		ok  bool
	}
	slots := make([]slot, len(unique))
	var wg sync.WaitGroup
	sem := make(chan struct{}, 6)
	for i, u := range unique {
		wg.Add(1)
		go func(i int, it wpSearchItem, slug string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			animeURL := siteBase + "/anime/" + slug + "/"
			r := provider.SearchResult{
				Title: strings.TrimSpace(html.UnescapeString(wpEpisodeSuffixRe.ReplaceAllString(it.Title, ""))),
				Slug:  slug,
				URL:   animeURL,
			}
			meta, merr := fetchAnimeMeta(ctx, animeURL)
			if merr != nil || meta.ID == "" {
				// Slug guess failed: read the episode page for its anime id.
				if id := fetchEpisodeAnimeID(ctx, it.URL); id != "" {
					meta.ID = id
				}
			}
			applyMeta(&r, meta)
			if r.ID != "" {
				if n, cerr := episodeTotal(ctx, r.ID); cerr == nil {
					r.Episodes = n
				}
				slots[i] = slot{res: r, ok: true}
			}
		}(i, u.item, u.slug)
	}
	wg.Wait()

	seen := map[string]bool{}
	out := make([]provider.SearchResult, 0, perPage)
	for _, s := range slots {
		if !s.ok || seen[s.res.ID] {
			continue
		}
		seen[s.res.ID] = true
		out = append(out, s.res)
	}
	sort.SliceStable(out, func(i, j int) bool {
		return titlematch.Rank(query, out[i].Title) > titlematch.Rank(query, out[j].Title)
	})
	return provider.SearchPage{
		Results:    out,
		Page:       page,
		PerPage:    perPage,
		HasMore:    totalPages > page,
		TotalPages: totalPages,
	}, nil
}

// suggestionSearch is the fallback path: the suggestion HTML only carries
// anime slugs, which are resolved to numeric ids and enriched.
func (p *Provider) suggestionSearch(ctx context.Context, query string, page, perPage int) (provider.SearchPage, error) {
	if page > 1 {
		return provider.SearchPage{Results: []provider.SearchResult{}, Page: page, PerPage: perPage}, nil
	}
	var resp struct {
		Success bool   `json:"success"`
		HTML    string `json:"html"`
	}
	if err := fetchAniwatch(ctx, "search/suggestions?keyword="+url.QueryEscape(query), &resp); err != nil {
		return provider.SearchPage{}, err
	}
	results := parseSuggestions(resp.HTML)
	var wg sync.WaitGroup
	sem := make(chan struct{}, 4)
	for i := range results {
		if results[i].URL == "" {
			continue
		}
		wg.Add(1)
		go func(r *provider.SearchResult) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			meta, err := fetchAnimeMeta(ctx, r.URL)
			if err != nil || meta.ID == "" {
				return
			}
			applyMeta(r, meta)
			if n, cerr := episodeTotal(ctx, r.ID); cerr == nil {
				r.Episodes = n
			}
		}(&results[i])
	}
	wg.Wait()
	out := results[:0]
	for _, r := range results {
		if r.ID != "" {
			out = append(out, r)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		return titlematch.Rank(query, out[i].Title) > titlematch.Rank(query, out[j].Title)
	})
	if len(out) > perPage {
		out = out[:perPage]
	}
	return provider.SearchPage{Results: out, Page: 1, PerPage: perPage}, nil
}

func parseSuggestions(page string) []provider.SearchResult {
	out := make([]provider.SearchResult, 0)
	for _, m := range suggestAnchorRe.FindAllStringSubmatch(page, -1) {
		attrs, inner := m[1], m[2]
		href := attr(attrs, "href")
		if href == "" {
			continue
		}
		title := ""
		if tm := suggestTitleRe.FindStringSubmatch(inner); tm != nil {
			title = strings.TrimSpace(html.UnescapeString(tagRe.ReplaceAllString(tm[1], "")))
		}
		slug := ""
		if u, err := url.Parse(href); err == nil {
			parts := strings.Split(strings.Trim(u.Path, "/"), "/")
			if len(parts) >= 2 && parts[0] == "anime" {
				slug = parts[1]
			}
		}
		out = append(out, provider.SearchResult{Title: title, Slug: slug, URL: href})
	}
	return out
}

// ---------- aniwatch metadata ----------

type animeMeta struct {
	ID          string
	Title       string
	Image       string
	Status      string
	Description string
	Genres      []string
}

func applyMeta(r *provider.SearchResult, m animeMeta) {
	if m.ID != "" {
		r.ID = m.ID
	}
	if m.Title != "" {
		r.Title = m.Title
	}
	if m.Image != "" {
		r.Image = m.Image
	}
	if m.Status != "" {
		r.Status = m.Status
	}
	if m.Description != "" {
		r.Description = m.Description
	}
	if len(m.Genres) > 0 {
		r.Genres = m.Genres
	}
}

func animeSlugFromEpisodeURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	slug := strings.Trim(u.Path, "/")
	if slug == "" || strings.Contains(slug, "/") {
		return ""
	}
	slug = episodeSlugRe.ReplaceAllString(slug, "")
	if slug == "" || slug == strings.Trim(u.Path, "/") {
		return ""
	}
	return slug
}

func getSite(ctx context.Context, rawURL string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", UserAgent)
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
	req.Header.Set("Referer", Referer)
	resp, err := apiClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("aniwatch %s: HTTP %d", rawURL, resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 2<<20))
}

func fetchAnimeMeta(ctx context.Context, animeURL string) (animeMeta, error) {
	u, err := url.Parse(animeURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return animeMeta{}, errors.New("aniwatch: invalid anime url")
	}
	body, err := getSite(ctx, animeURL)
	if err != nil {
		return animeMeta{}, err
	}
	return parseAnimeMeta(body), nil
}

func parseAnimeMeta(body []byte) animeMeta {
	var m animeMeta
	if mm := animeIDRe.FindSubmatch(body); mm != nil {
		m.ID = string(mm[1])
	} else if mm := episodeAnimeIDRe.FindSubmatch(body); mm != nil {
		m.ID = string(mm[1])
	}
	if mm := animeTitleRe.FindSubmatch(body); mm != nil {
		m.Title = strings.TrimSpace(html.UnescapeString(tagRe.ReplaceAllString(string(mm[1]), "")))
	}
	if mm := animePosterRe.FindSubmatch(body); mm != nil {
		m.Image = html.UnescapeString(string(mm[1]))
	}
	if mm := animeStatusRe.FindSubmatch(body); mm != nil {
		m.Status = strings.TrimSpace(html.UnescapeString(string(mm[1])))
	}
	if mm := animeOverviewRe.FindSubmatch(body); mm != nil {
		m.Description = strings.TrimSpace(html.UnescapeString(tagRe.ReplaceAllString(string(mm[1]), " ")))
		m.Description = strings.Join(strings.Fields(m.Description), " ")
	}
	if mm := animeGenresRe.FindSubmatch(body); mm != nil {
		for _, a := range anchorTextRe.FindAllSubmatch(mm[1], -1) {
			if g := strings.TrimSpace(html.UnescapeString(tagRe.ReplaceAllString(string(a[1]), ""))); g != "" {
				m.Genres = append(m.Genres, g)
			}
		}
	}
	return m
}

func fetchEpisodeAnimeID(ctx context.Context, episodeURL string) string {
	body, err := getSite(ctx, episodeURL)
	if err != nil {
		return ""
	}
	if m := episodeAnimeIDRe.FindSubmatch(body); m != nil {
		return string(m[1])
	}
	if m := animeIDRe.FindSubmatch(body); m != nil {
		return string(m[1])
	}
	return ""
}

// ---------- episode count cache ----------

type epCountEntry struct {
	n       int
	expires time.Time
}

var (
	epCountMu    sync.Mutex
	epCountCache = map[string]epCountEntry{}
)

func episodeTotal(ctx context.Context, animeID string) (int, error) {
	epCountMu.Lock()
	e, ok := epCountCache[animeID]
	epCountMu.Unlock()
	if ok && time.Now().Before(e.expires) {
		return e.n, nil
	}
	var resp struct {
		Status     bool   `json:"status"`
		HTML       string `json:"html"`
		TotalItems int    `json:"totalItems"`
	}
	if err := fetchAniwatch(ctx, "episode/list/"+url.PathEscape(animeID), &resp); err != nil {
		return 0, err
	}
	n := resp.TotalItems
	if n == 0 {
		n = len(parseEpisodes(resp.HTML))
	}
	epCountMu.Lock()
	if len(epCountCache) >= 2000 {
		epCountCache = map[string]epCountEntry{}
	}
	epCountCache[animeID] = epCountEntry{n: n, expires: time.Now().Add(10 * time.Minute)}
	epCountMu.Unlock()
	return n, nil
}

// ---------- home catalog ----------

var (
	homeHeadingRe   = regexp.MustCompile(`(?is)<h2[^>]*class="[^"]*cat-heading[^"]*"[^>]*>(.*?)</h2>`)
	homeStdCardRe   = regexp.MustCompile(`(?is)<img[^>]*?\b(?:data-src|src)="([^"]+)"[^>]*>\s*<a\s+href="([^"]+)"\s+class="[^"]*film-poster-ahref[^"]*"\s+title="([^"]*)"`)
	homeTrendCardRe = regexp.MustCompile(`(?is)<div class="film-title[^"]*"[^>]*>(.*?)</div>.*?<a\s+href="([^"]+)"\s+class="film-poster"[^>]*>\s*<img[^>]*?\b(?:data-src|src)="([^"]+)"`)
)

type homeCard struct {
	Slug  string
	Title string
	Image string
}

// Catalog parses aniwatch's home page sections (Trending, Latest Episode, New
// On Aniwatch, Top Upcoming) and enriches them like search results.
func (p *Provider) Catalog(ctx context.Context, section string, opts url.Values) (provider.SearchPage, error) {
	page, perPage := provider.PageOpts(opts, 50)
	body, err := getSite(ctx, siteBase+"/")
	if err != nil {
		return provider.SearchPage{}, err
	}
	sections := parseHomeSections(body)
	name := map[string]string{
		"trending": "trending",
		"popular":  "trending",
		"latest":   "latest episode",
		"new":      "new on aniwatch",
		"upcoming": "top upcoming",
	}[strings.ToLower(section)]
	if name == "" {
		name = "trending"
	}
	cards := sections[name]
	results := p.enrichHomeCards(ctx, cards)
	return provider.Paginate(results, page, perPage, len(results)), nil
}

func parseHomeSections(body []byte) map[string][]homeCard {
	out := map[string][]homeCard{}
	heads := homeHeadingRe.FindAllSubmatchIndex(body, -1)
	for i, h := range heads {
		title := strings.ToLower(strings.TrimSpace(html.UnescapeString(tagRe.ReplaceAllString(string(body[h[2]:h[3]]), ""))))
		start := h[1]
		end := len(body)
		if i+1 < len(heads) {
			end = heads[i+1][0]
		}
		slice := body[start:end]
		var cards []homeCard
		seen := map[string]bool{}
		add := func(href, title, image string) {
			slug := ""
			if strings.Contains(href, "/anime/") {
				if u, err := url.Parse(href); err == nil {
					parts := strings.Split(strings.Trim(u.Path, "/"), "/")
					if len(parts) >= 2 && parts[0] == "anime" {
						slug = parts[1]
					}
				}
			} else {
				slug = animeSlugFromEpisodeURL(href)
			}
			if slug == "" || seen[slug] {
				return
			}
			seen[slug] = true
			cards = append(cards, homeCard{
				Slug:  slug,
				Title: strings.TrimSpace(html.UnescapeString(tagRe.ReplaceAllString(title, ""))),
				Image: html.UnescapeString(image),
			})
		}
		for _, m := range homeTrendCardRe.FindAllSubmatch(slice, -1) {
			add(string(m[2]), string(m[1]), string(m[3]))
		}
		for _, m := range homeStdCardRe.FindAllSubmatch(slice, -1) {
			add(string(m[2]), string(m[3]), string(m[1]))
		}
		out[title] = cards
	}
	return out
}

func (p *Provider) enrichHomeCards(ctx context.Context, cards []homeCard) []provider.SearchResult {
	type slot struct {
		res provider.SearchResult
		ok  bool
	}
	slots := make([]slot, len(cards))
	var wg sync.WaitGroup
	sem := make(chan struct{}, 6)
	for i, c := range cards {
		wg.Add(1)
		go func(i int, c homeCard) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			animeURL := siteBase + "/anime/" + c.Slug + "/"
			r := provider.SearchResult{Title: c.Title, Slug: c.Slug, URL: animeURL, Image: c.Image}
			meta, err := fetchAnimeMeta(ctx, animeURL)
			if err != nil || meta.ID == "" {
				return
			}
			applyMeta(&r, meta)
			if n, cerr := episodeTotal(ctx, r.ID); cerr == nil {
				r.Episodes = n
			}
			slots[i] = slot{res: r, ok: true}
		}(i, c)
	}
	wg.Wait()
	out := make([]provider.SearchResult, 0, len(cards))
	for _, s := range slots {
		if s.ok {
			out = append(out, s.res)
		}
	}
	return out
}

// ---------- provider methods ----------

func (p *Provider) Episodes(ctx context.Context, animeID string, _ url.Values) ([]provider.Episode, error) {
	eps, err := FetchEpisodes(ctx, animeID)
	if err != nil {
		return nil, err
	}
	out := make([]provider.Episode, len(eps))
	for i, e := range eps {
		out[i] = provider.Episode{Number: e.Number, ID: e.ID, Title: e.Title, URL: e.URL}
	}
	return out, nil
}

func (p *Provider) Servers(ctx context.Context, episodeID string, _ url.Values) ([]provider.Server, error) {
	servers, err := FetchServers(ctx, episodeID)
	if err != nil {
		return nil, err
	}
	out := make([]provider.Server, len(servers))
	for i, s := range servers {
		out[i] = provider.Server{Type: s.Type, Track: s.Type, Name: s.Name, URL: s.URL}
	}
	return out, nil
}

func (p *Provider) Stream(ctx context.Context, rawURL string, _ url.Values) provider.Source {
	src := ResolveSource(ctx, rawURL)
	out := provider.Source{
		Source: src.Source,
		Type:   src.Type,
		Embed:  src.Embed,
		Error:  src.Error,
	}
	if src.Referer != "" {
		out.Headers = map[string]string{"Referer": src.Referer}
	}
	for _, t := range src.Tracks {
		out.Tracks = append(out.Tracks, provider.Track{File: t.File, Label: t.Label, Kind: t.Kind, Default: t.Default})
	}
	return out
}
