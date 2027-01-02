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

	"aniwatchproxy/internal/cache"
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

// siteBase is a var so tests can point it at httptest.
var siteBase = "https://aniwatchtv.ro"

var (
	suggestAnchorRe   = regexp.MustCompile(`(?is)<a\b([^>]*\bclass\s*=\s*"[^"]*\bnav-item\b[^"]*"[^>]*)>(.*?)</a>`)
	suggestTitleRe    = regexp.MustCompile(`(?is)<h3[^>]*>(.*?)</h3>`)
	tagRe             = regexp.MustCompile(`(?s)<[^>]+>`)
	animeIDRe         = regexp.MustCompile(`data-animeid="(\d+)"`)
	episodeAnimeIDRe  = regexp.MustCompile(`data-anime-id="(\d+)"`)
	animeTitleRe      = regexp.MustCompile(`(?is)<h2[^>]*class="[^"]*film-name[^"]*"[^>]*>(.*?)</h2>`)
	animeLinkRe       = regexp.MustCompile(`(?is)<h2[^>]*class="[^"]*film-name[^"]*"[^>]*>\s*<a\s+href="([^"]+)"`)
	animePosterRe     = regexp.MustCompile(`(?is)<div class="anisc-poster">.*?<img[^>]+src="([^"]+)"`)
	animeStatusRe     = regexp.MustCompile(`(?is)item-head">Status:</span>\s*<span class="name">([^<]+)</span>`)
	animeAiredRe      = regexp.MustCompile(`(?is)item-head">Aired:</span>\s*<span class="name">(.*?)</span>`)
	animeYearRe       = regexp.MustCompile(`\b(?:19|20)\d{2}\b`)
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
			meta, canonURL := resolveMeta(ctx, animeURL, it.URL)
			if canonURL != "" {
				r.Slug = homeSlug(canonURL)
				r.URL = canonURL
			}
			if meta.ID == "" {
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
	Year        int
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
	if m.Year > 0 && r.Year == 0 {
		r.Year = m.Year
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

var (
	metaCache  = cache.New[animeMeta](2000, 10*time.Minute)
	metaFlight cache.Group[animeMeta]
)

func fetchAnimeMeta(ctx context.Context, animeURL string) (animeMeta, error) {
	u, err := url.Parse(animeURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return animeMeta{}, errors.New("aniwatch: invalid anime url")
	}
	if m, ok := metaCache.Get(animeURL); ok {
		return m, nil
	}
	return metaFlight.Do(animeURL, func() (animeMeta, error) {
		if m, ok := metaCache.Get(animeURL); ok {
			return m, nil
		}
		body, err := getSite(ctx, animeURL)
		if err != nil {
			return animeMeta{}, err
		}
		m := parseAnimeMeta(body)
		if m.ID != "" {
			metaCache.Put(animeURL, m)
		}
		return m, nil
	})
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
	if mm := animeAiredRe.FindSubmatch(body); mm != nil {
		if y := animeYearRe.FindSubmatch(mm[1]); y != nil {
			m.Year, _ = strconv.Atoi(string(y[0]))
		}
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

// animeURLFromEpisodePage reads the episode page's title link to find the
// anime's canonical page: episode slugs don't always match the anime slug
// (e.g. /aoki-denshou-welsh-shedar-episode-6/ → /anime/welsh-shedar/).
func animeURLFromEpisodePage(ctx context.Context, episodeURL string) string {
	body, err := getSite(ctx, episodeURL)
	if err != nil {
		return ""
	}
	m := animeLinkRe.FindSubmatch(body)
	if m == nil {
		return ""
	}
	href := html.UnescapeString(string(m[1]))
	u, err := url.Parse(href)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || !strings.Contains(u.Path, "/anime/") {
		return ""
	}
	return href
}

// resolveMeta fetches meta from the guessed animeURL and, if the guess misses
// (the page 301s home), resolves the canonical anime URL via the episode page.
// It returns the meta and the canonical anime URL ("" when unresolved).
func resolveMeta(ctx context.Context, animeURL, episodeURL string) (animeMeta, string) {
	meta, err := fetchAnimeMeta(ctx, animeURL)
	if err == nil && meta.ID != "" {
		return meta, animeURL
	}
	if episodeURL != "" && episodeURL != animeURL {
		if u := animeURLFromEpisodePage(ctx, episodeURL); u != "" && u != animeURL {
			if m, err := fetchAnimeMeta(ctx, u); err == nil && m.ID != "" {
				return m, u
			}
		}
	}
	return meta, ""
}

// ---------- episode count cache ----------

var (
	epCountCache  = cache.New[int](2000, 10*time.Minute)
	epCountFlight cache.Group[int]
)

func episodeTotal(ctx context.Context, animeID string) (int, error) {
	if n, ok := epCountCache.Get(animeID); ok {
		return n, nil
	}
	return epCountFlight.Do(animeID, func() (int, error) {
		if n, ok := epCountCache.Get(animeID); ok {
			return n, nil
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
		epCountCache.Put(animeID, n)
		return n, nil
	})
}

// ---------- home catalog ----------

var (
	homeCache  = cache.New[[]byte](4, 2*time.Minute)
	homeFlight cache.Group[[]byte]
)

// fetchHome caches the home page briefly and shares one fetch across the
// parallel catalog section requests fired by the frontend.
func fetchHome(ctx context.Context) ([]byte, error) {
	if b, ok := homeCache.Get("home"); ok {
		return b, nil
	}
	return homeFlight.Do("home", func() ([]byte, error) {
		if b, ok := homeCache.Get("home"); ok {
			return b, nil
		}
		b, err := getSite(ctx, siteBase+"/")
		if err != nil {
			return nil, err
		}
		homeCache.Put("home", b)
		return b, nil
	})
}

var (
	homeHeadingRe      = regexp.MustCompile(`(?is)<h2[^>]*class="[^"]*cat-heading[^"]*"[^>]*>(.*?)</h2>`)
	homeTrendCardRe    = regexp.MustCompile(`(?is)<div class="film-title[^"]*"[^>]*>(.*?)</div>.*?<a\s+href="([^"]+)"\s+class="film-poster"[^>]*>\s*<img[^>]*?\b(?:data-src|src)="([^"]+)"`)
	homeItemRe         = regexp.MustCompile(`(?is)<div class="flw-item[^"]*">(.*?)<div class="clearfix"></div>`)
	homePosterAnchorRe = regexp.MustCompile(`(?is)<a\b[^>]*\bfilm-poster-ahref\b[^>]*>`)
	homeImgRe          = regexp.MustCompile(`(?is)<img[^>]*?\b(?:data-src|src)="([^"]+)"`)
	homeFormatRe       = regexp.MustCompile(`(?is)<span class="fdi-item">([^<]+)</span>`)
	homeTickRe         = regexp.MustCompile(`(?is)<div class="tick-item tick-(eps|sub|dub)">(?:<i[^>]*></i>)?\s*(\d+)`)
	homeSlugIDRe1      = regexp.MustCompile(`(?is)data-id="(\d+)"[^>]*>\s*<a\s+href="[^"]*/anime/([a-z0-9-]+)/"`)
	homeSlugIDRe2      = regexp.MustCompile(`(?is)<a\s+href="[^"]*/anime/([a-z0-9-]+)/"[^>]*data-id="(\d+)"`)
)

type homeCard struct {
	ID       string
	Slug     string
	Title    string
	Image    string
	Format   string
	Episodes int
	Href     string
}

// Catalog parses aniwatch's home page sections (Trending, Latest Episode, New
// On Aniwatch, Top Upcoming) and enriches every card with its anime page meta
// (description, genres, status, year) and episode count from the cached loaders.
func (p *Provider) Catalog(ctx context.Context, section string, opts url.Values) (provider.SearchPage, error) {
	page, perPage := provider.PageOpts(opts, 50)
	body, err := fetchHome(ctx)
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

// homeSlugIDs maps anime slugs to numeric ids from every data-id anchor on the
// page, so trending swiper slides (which lack data-id) can reuse them.
func homeSlugIDs(body []byte) map[string]string {
	ids := map[string]string{}
	for _, m := range homeSlugIDRe1.FindAllSubmatch(body, -1) {
		ids[string(m[2])] = string(m[1])
	}
	for _, m := range homeSlugIDRe2.FindAllSubmatch(body, -1) {
		ids[string(m[1])] = string(m[2])
	}
	return ids
}

func homeSlug(href string) string {
	if strings.Contains(href, "/anime/") {
		if u, err := url.Parse(href); err == nil {
			parts := strings.Split(strings.Trim(u.Path, "/"), "/")
			if len(parts) >= 2 && parts[0] == "anime" {
				return parts[1]
			}
		}
		return ""
	}
	return animeSlugFromEpisodeURL(href)
}

func parseHomeSections(body []byte) map[string][]homeCard {
	ids := homeSlugIDs(body)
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
		add := func(c homeCard) {
			if c.Slug == "" || seen[c.Slug] {
				return
			}
			if c.ID == "" {
				c.ID = ids[c.Slug]
			}
			seen[c.Slug] = true
			cards = append(cards, c)
		}
		for _, m := range homeTrendCardRe.FindAllSubmatch(slice, -1) {
			add(homeCard{
				Slug:  homeSlug(string(m[2])),
				Title: strings.TrimSpace(html.UnescapeString(tagRe.ReplaceAllString(string(m[1]), ""))),
				Image: html.UnescapeString(string(m[3])),
				Href:  string(m[2]),
			})
		}
		for _, m := range homeItemRe.FindAllSubmatch(slice, -1) {
			block := m[1]
			a := homePosterAnchorRe.FindSubmatch(block)
			if a == nil {
				continue
			}
			tag := string(a[0])
			href := attr(tag, "href")
			c := homeCard{
				ID:    attr(tag, "data-id"),
				Slug:  homeSlug(href),
				Title: strings.TrimSpace(html.UnescapeString(tagRe.ReplaceAllString(attr(tag, "title"), ""))),
				Href:  href,
			}
			if im := homeImgRe.FindSubmatch(block); im != nil {
				c.Image = html.UnescapeString(string(im[1]))
			}
			if fm := homeFormatRe.FindSubmatch(block); fm != nil {
				c.Format = strings.TrimSpace(html.UnescapeString(string(fm[1])))
			}
			eps, sub, dub := 0, 0, 0
			for _, tm := range homeTickRe.FindAllSubmatch(block, -1) {
				n, _ := strconv.Atoi(string(tm[2]))
				switch string(tm[1]) {
				case "eps":
					eps = n
				case "sub":
					sub = n
				case "dub":
					dub = n
				}
			}
			c.Episodes = eps
			if c.Episodes == 0 {
				c.Episodes = sub
			}
			if c.Episodes == 0 {
				c.Episodes = dub
			}
			add(c)
		}
		out[title] = cards
	}
	return out
}

func homeCardResult(c homeCard) provider.SearchResult {
	return provider.SearchResult{
		ID:       c.ID,
		Title:    c.Title,
		Slug:     c.Slug,
		URL:      siteBase + "/anime/" + c.Slug + "/",
		Image:    c.Image,
		Format:   c.Format,
		Episodes: c.Episodes,
	}
}

// enrichHomeCards fills every card with the full anime page meta and the
// episode count when the home HTML didn't carry it. Meta and episode lookups
// are cached + coalesced, so warm loads cost no upstream requests.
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
			r := homeCardResult(c)
			meta, canonURL := resolveMeta(ctx, siteBase+"/anime/"+c.Slug+"/", c.Href)
			if canonURL != "" {
				r.Slug = homeSlug(canonURL)
				r.URL = canonURL
			}
			applyMeta(&r, meta)
			if r.ID == "" {
				return
			}
			if r.Episodes == 0 {
				if n, cerr := episodeTotal(ctx, r.ID); cerr == nil {
					r.Episodes = n
				}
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
