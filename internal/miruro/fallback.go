package miruro

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"aniwatchproxy/internal/aniwatch"
	"aniwatchproxy/internal/aniyan"
	"aniwatchproxy/internal/provider"
	"aniwatchproxy/internal/titlematch"
)

var (
	anilistEndpoint = "https://graphql.anilist.co"
)

const fallbackTTL = 5 * time.Minute

type cachedServers struct {
	servers []provider.Server
	expires time.Time
}

// fallbackProvider is the subset of another gateway provider used when miruro
// itself is unreachable. Tests inject fakes through it.
type fallbackProvider interface {
	Search(ctx context.Context, query string, opts url.Values) (provider.SearchPage, error)
	Episodes(ctx context.Context, id string, opts url.Values) ([]provider.Episode, error)
	Servers(ctx context.Context, id string, opts url.Values) ([]provider.Server, error)
}

func (p *Provider) aniwatchProvider() fallbackProvider {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.aw == nil {
		p.aw = aniwatch.NewProvider()
	}
	return p.aw
}

func (p *Provider) aniyanProvider() fallbackProvider {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.an == nil {
		p.an = aniyan.NewProvider()
	}
	return p.an
}

func (p *Provider) rememberTitle(id, title string) {
	id, title = strings.TrimSpace(id), strings.TrimSpace(title)
	if id == "" || title == "" {
		return
	}
	p.mu.Lock()
	if p.titles == nil {
		p.titles = map[string]string{}
	}
	if len(p.titles) >= 2000 {
		p.titles = map[string]string{}
	}
	p.titles[id] = title
	p.mu.Unlock()
}

func (p *Provider) titleFor(ctx context.Context, id string) string {
	p.mu.RLock()
	t := p.titles[id]
	p.mu.RUnlock()
	if t != "" {
		return t
	}
	if isDigits(id) {
		if meta, err := p.anilistByID(ctx, id); err == nil {
			if title := meta.DisplayTitle(); title != "" {
				p.rememberTitle(id, title)
				return title
			}
		}
	}
	return ""
}

func (p *Provider) cachedFallback(episodeID string) ([]provider.Server, bool) {
	p.mu.RLock()
	c, ok := p.fallbackCache[episodeID]
	p.mu.RUnlock()
	if !ok || time.Now().After(c.expires) {
		return nil, false
	}
	out := make([]provider.Server, len(c.servers))
	copy(out, c.servers)
	return out, true
}

func (p *Provider) storeFallback(episodeID string, servers []provider.Server) {
	cp := make([]provider.Server, len(servers))
	copy(cp, servers)
	p.mu.Lock()
	if p.fallbackCache == nil {
		p.fallbackCache = map[string]cachedServers{}
	}
	now := time.Now()
	if len(p.fallbackCache) >= 500 {
		for k, v := range p.fallbackCache {
			if now.After(v.expires) {
				delete(p.fallbackCache, k)
			}
		}
		if len(p.fallbackCache) >= 500 {
			p.fallbackCache = map[string]cachedServers{}
		}
	}
	p.fallbackCache[episodeID] = cachedServers{servers: cp, expires: now.Add(fallbackTTL)}
	p.mu.Unlock()
}

// ---------- AniList GraphQL ----------

type anilistMedia struct {
	ID    int `json:"id"`
	Title struct {
		English string `json:"english"`
		Romaji  string `json:"romaji"`
		Native  string `json:"native"`
	} `json:"title"`
	CoverImage struct {
		Large string `json:"large"`
	} `json:"coverImage"`
	Format      string   `json:"format"`
	Status      string   `json:"status"`
	SeasonYear  int      `json:"seasonYear"`
	Episodes    int      `json:"episodes"`
	Description string   `json:"description"`
	Genres      []string `json:"genres"`
}

func (m anilistMedia) DisplayTitle() string {
	for _, s := range []string{m.Title.English, m.Title.Romaji, m.Title.Native} {
		if s != "" {
			return s
		}
	}
	return ""
}

func (p *Provider) anilistQuery(ctx context.Context, query string, vars map[string]any, out any) error {
	payload, err := json.Marshal(map[string]any{"query": query, "variables": vars})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, anilistEndpoint, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	ua := userAgent
	if p.C != nil && p.C.UserAgent != "" {
		ua = p.C.UserAgent
	}
	req.Header.Set("User-Agent", ua)
	client := http.DefaultClient
	if p.C != nil && p.C.HTTP != nil {
		client = p.C.HTTP
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("anilist: HTTP %d", resp.StatusCode)
	}
	var env struct {
		Data   json.RawMessage `json:"data"`
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		return fmt.Errorf("anilist: %w", err)
	}
	if len(env.Errors) > 0 {
		return fmt.Errorf("anilist: %s", env.Errors[0].Message)
	}
	return json.Unmarshal(env.Data, out)
}

func (p *Provider) anilistSearch(ctx context.Context, query string, page, perPage int) (provider.SearchPage, error) {
	const q = `query ($search: String, $page: Int, $perPage: Int) {
	  Page(page: $page, perPage: $perPage) {
	    pageInfo { hasNextPage }
	    media(search: $search, type: ANIME, isAdult: false, sort: SEARCH_MATCH) {
	      id title { english romaji native } coverImage { large } format status seasonYear episodes
	      description(asHtml: false) genres
	    }
	  }
	}`
	var data struct {
		Page struct {
			PageInfo struct {
				HasNextPage bool `json:"hasNextPage"`
			} `json:"pageInfo"`
			Media []anilistMedia `json:"media"`
		} `json:"Page"`
	}
	if err := p.anilistQuery(ctx, q, map[string]any{"search": query, "page": page, "perPage": perPage}, &data); err != nil {
		return provider.SearchPage{}, err
	}
	out := make([]provider.SearchResult, 0, len(data.Page.Media))
	for _, m := range data.Page.Media {
		id := strconv.Itoa(m.ID)
		out = append(out, provider.SearchResult{
			ID:          id,
			Title:       m.DisplayTitle(),
			URL:         pBaseWatch + id,
			Image:       m.CoverImage.Large,
			Format:      m.Format,
			Status:      m.Status,
			Year:        m.SeasonYear,
			Episodes:    m.Episodes,
			Description: m.Description,
			Genres:      m.Genres,
		})
	}
	return provider.SearchPage{
		Results: out,
		Page:    page,
		PerPage: perPage,
		HasMore: data.Page.PageInfo.HasNextPage,
	}, nil
}

func (p *Provider) anilistByID(ctx context.Context, id string) (anilistMedia, error) {
	n, err := strconv.Atoi(id)
	if err != nil || n <= 0 {
		return anilistMedia{}, errors.New("anilist: id must be numeric")
	}
	const q = `query ($id: Int) {
	  Media(id: $id, type: ANIME) {
	    id title { english romaji native } coverImage { large } format seasonYear episodes
	  }
	}`
	var data struct {
		Media anilistMedia `json:"Media"`
	}
	if err := p.anilistQuery(ctx, q, map[string]any{"id": n}, &data); err != nil {
		return anilistMedia{}, err
	}
	return data.Media, nil
}

// Catalog serves trending/popular/latest/upcoming/top lists from AniList,
// which works even when miruro.to itself is Cloudflare-blocked. Results are
// AniList-keyed, matching the provider's search fallback IDs.
func (p *Provider) Catalog(ctx context.Context, section string, opts url.Values) (provider.SearchPage, error) {
	page, perPage := provider.PageOpts(opts, 50)
	sort := "TRENDING_DESC"
	extra := ""
	switch strings.ToLower(section) {
	case "popular":
		sort = "POPULARITY_DESC"
	case "latest", "new":
		sort = "START_DATE_DESC"
	case "upcoming":
		sort = "POPULARITY_DESC"
		extra = ", status: NOT_YET_RELEASED"
	case "top":
		sort = "SCORE_DESC"
	}
	q := fmt.Sprintf(`query ($page: Int, $perPage: Int) {
	  Page(page: $page, perPage: $perPage) {
	    pageInfo { hasNextPage }
	    media(type: ANIME, isAdult: false, sort: [%s]%s) {
	      id title { english romaji native } coverImage { large } format status seasonYear episodes
	      description(asHtml: false) genres
	    }
	  }
	}`, sort, extra)
	var data struct {
		Page struct {
			PageInfo struct {
				HasNextPage bool `json:"hasNextPage"`
			} `json:"pageInfo"`
			Media []anilistMedia `json:"media"`
		} `json:"Page"`
	}
	if err := p.anilistQuery(ctx, q, map[string]any{"page": page, "perPage": perPage}, &data); err != nil {
		return provider.SearchPage{}, err
	}
	out := make([]provider.SearchResult, 0, len(data.Page.Media))
	for _, m := range data.Page.Media {
		id := strconv.Itoa(m.ID)
		out = append(out, provider.SearchResult{
			ID:          id,
			Title:       m.DisplayTitle(),
			URL:         pBaseWatch + id,
			Image:       m.CoverImage.Large,
			Format:      m.Format,
			Status:      m.Status,
			Year:        m.SeasonYear,
			Episodes:    m.Episodes,
			Description: m.Description,
			Genres:      m.Genres,
		})
	}
	return provider.SearchPage{Results: out, Page: page, PerPage: perPage, HasMore: data.Page.PageInfo.HasNextPage}, nil
}

// ---------- cross-provider title matching ----------

type fallbackCandidate struct {
	source   string
	id       string
	title    string
	episodes int
	score    int
}

type fallbackMatch struct {
	source   string
	id       string
	title    string
	episodes int
	score    int
	expires  time.Time
}

func (p *Provider) cachedMatch(animeID string) (fallbackMatch, bool) {
	p.mu.RLock()
	m, ok := p.matches[animeID]
	p.mu.RUnlock()
	if !ok || time.Now().After(m.expires) {
		return fallbackMatch{}, false
	}
	return m, true
}

func (p *Provider) storeMatch(animeID string, m fallbackMatch) {
	m.expires = time.Now().Add(fallbackTTL)
	p.mu.Lock()
	if p.matches == nil {
		p.matches = map[string]fallbackMatch{}
	}
	now := time.Now()
	if len(p.matches) >= 1000 {
		for k, v := range p.matches {
			if now.After(v.expires) {
				delete(p.matches, k)
			}
		}
		if len(p.matches) >= 1000 {
			p.matches = map[string]fallbackMatch{}
		}
	}
	p.matches[animeID] = m
	p.mu.Unlock()
}

// gatherCandidates searches aniyan and aniwatch for title and returns results
// whose titles are close enough to be the same show, best match first. Titles
// that merely start with the query (e.g. "Doraemon (2005)" for "Doraemon") are
// kept as low-priority fallbacks after all strict matches.
func (p *Provider) gatherCandidates(ctx context.Context, title string) []fallbackCandidate {
	var cands []fallbackCandidate
	add := func(source string, r provider.SearchResult) {
		sc := titlematch.Score(title, r.Title)
		if sc < 50 {
			sc = titlematch.PrefixScore(title, r.Title)
		}
		if sc <= 0 {
			return
		}
		cands = append(cands, fallbackCandidate{source: source, id: r.ID, title: r.Title, episodes: r.Episodes, score: sc})
	}
	if an := p.aniyanProvider(); an != nil {
		if pg, err := an.Search(ctx, title, nil); err == nil {
			for _, r := range pg.Results {
				add("aniyan", r)
			}
		}
	}
	if aw := p.aniwatchProvider(); aw != nil {
		if pg, err := aw.Search(ctx, title, nil); err == nil {
			for _, r := range pg.Results {
				add("aniwatch", r)
			}
		}
	}
	// Strict matches (>=50) first; within the same tier prefer the longer
	// series (Doraemon (2005) over Doraemon (US) / movies).
	sort.SliceStable(cands, func(i, j int) bool {
		if cands[i].score != cands[j].score {
			return cands[i].score > cands[j].score
		}
		return cands[i].episodes > cands[j].episodes
	})
	return cands
}

// bestMatch returns the cached fallback title for animeID or finds and caches
// the highest-scoring candidate.
func (p *Provider) bestMatch(ctx context.Context, animeID, title string) (fallbackMatch, bool) {
	if m, ok := p.cachedMatch(animeID); ok {
		return m, true
	}
	cands := p.gatherCandidates(ctx, title)
	if len(cands) == 0 {
		return fallbackMatch{}, false
	}
	c := cands[0]
	m := fallbackMatch{source: c.source, id: c.id, title: c.title, episodes: c.episodes, score: c.score}
	p.storeMatch(animeID, m)
	return m, true
}

func (p *Provider) episodesForMatch(ctx context.Context, m fallbackMatch) ([]provider.Episode, error) {
	switch m.source {
	case "aniyan":
		return p.aniyanProvider().Episodes(ctx, m.id, nil)
	case "aniwatch":
		return p.aniwatchProvider().Episodes(ctx, m.id, nil)
	}
	return nil, fmt.Errorf("unknown fallback source %q", m.source)
}

func (p *Provider) serversForMatch(ctx context.Context, m fallbackMatch, n int) ([]provider.Server, error) {
	eps, err := p.episodesForMatch(ctx, m)
	if err != nil {
		return nil, err
	}
	for _, e := range eps {
		if e.Number != n {
			continue
		}
		var servers []provider.Server
		switch m.source {
		case "aniyan":
			servers, err = p.aniyanProvider().Servers(ctx, e.ID, nil)
		case "aniwatch":
			servers, err = p.aniwatchProvider().Servers(ctx, e.ID, nil)
		default:
			err = fmt.Errorf("unknown fallback source %q", m.source)
		}
		if err != nil {
			return nil, err
		}
		for i := range servers {
			servers[i].Name = m.source + " · " + servers[i].Name
		}
		return servers, nil
	}
	return nil, fmt.Errorf("%s %q has no episode %d", m.source, m.title, n)
}

// fallbackEpisodes returns the matched provider's episode list (with real
// titles) for animeID, trying the best title match and then the next few
// candidates. It returns ok=false when no provider matches.
func (p *Provider) fallbackEpisodes(ctx context.Context, animeID, title string) ([]provider.Episode, bool) {
	// Only strict title matches supply the episode list; prefix fallbacks
	// (e.g. "Doraemon (2005)" for "Doraemon") are reserved for playback.
	if m, ok := p.bestMatch(ctx, animeID, title); ok && m.score >= 50 {
		if eps, err := p.episodesForMatch(ctx, m); err == nil && len(eps) > 0 {
			return eps, true
		}
	}
	tried := 0
	for _, c := range p.gatherCandidates(ctx, title) {
		if c.score < 50 || tried >= 4 {
			continue
		}
		tried++
		m := fallbackMatch{source: c.source, id: c.id, title: c.title, episodes: c.episodes, score: c.score}
		eps, err := p.episodesForMatch(ctx, m)
		if err != nil || len(eps) == 0 {
			continue
		}
		p.storeMatch(animeID, m)
		return eps, true
	}
	return nil, false
}

// fallbackServers matches the AniList title against aniyan and aniwatch and
// returns the servers of the best title match for the requested episode.
func (p *Provider) fallbackServers(ctx context.Context, animeID, title, epNum string) ([]provider.Server, error) {
	n, err := strconv.Atoi(epNum)
	if err != nil || n <= 0 {
		return nil, fmt.Errorf("invalid episode number %q", epNum)
	}
	if m, ok := p.bestMatch(ctx, animeID, title); ok {
		if servers, ferr := p.serversForMatch(ctx, m, n); ferr == nil && len(servers) > 0 {
			return servers, nil
		}
	}
	var lastErr error
	tried := 0
	for _, c := range p.gatherCandidates(ctx, title) {
		if c.episodes > 0 && n > c.episodes {
			continue
		}
		if tried >= 4 {
			break
		}
		tried++
		m := fallbackMatch{source: c.source, id: c.id, title: c.title, episodes: c.episodes, score: c.score}
		servers, ferr := p.serversForMatch(ctx, m, n)
		if ferr != nil {
			lastErr = ferr
			continue
		}
		if len(servers) == 0 {
			lastErr = fmt.Errorf("%s %q has no episode %d", c.source, c.title, n)
			continue
		}
		p.storeMatch(animeID, m)
		return servers, nil
	}
	if lastErr != nil {
		return nil, lastErr
	}
	return nil, fmt.Errorf("no matching title for %q", title)
}
