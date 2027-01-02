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

	"aniwatchproxy/internal/anilist"
	"aniwatchproxy/internal/aniwatch"
	"aniwatchproxy/internal/aniyan"
	"aniwatchproxy/internal/cache"
	"aniwatchproxy/internal/provider"
	"aniwatchproxy/internal/titlematch"
)

var (
	anilistEndpoint = "https://graphql.anilist.co"
)

const fallbackTTL = 5 * time.Minute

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
	p.rememberTitles(id, title)
}

// rememberTitles records the display title plus every known alias (AniList
// english/romaji/native/synonyms) for cross-provider title matching.
func (p *Provider) rememberTitles(id string, titles ...string) {
	id = strings.TrimSpace(id)
	if id == "" {
		return
	}
	cleaned := uniqueTitles(titles)
	if len(cleaned) == 0 {
		return
	}
	p.mu.Lock()
	if p.titles == nil {
		p.titles = map[string]string{}
	}
	if p.aliases == nil {
		p.aliases = map[string][]string{}
	}
	if len(p.titles) >= 2000 {
		p.titles = map[string]string{}
		p.aliases = map[string][]string{}
	}
	if p.titles[id] == "" {
		p.titles[id] = cleaned[0]
	}
	existing := p.aliases[id]
	seen := make(map[string]bool, len(existing))
	for _, t := range existing {
		seen[strings.ToLower(t)] = true
	}
	for _, t := range cleaned {
		if !seen[strings.ToLower(t)] {
			existing = append(existing, t)
			seen[strings.ToLower(t)] = true
		}
	}
	p.aliases[id] = existing
	p.mu.Unlock()
}

func uniqueTitles(titles []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(titles))
	for _, t := range titles {
		t = strings.TrimSpace(t)
		if t == "" {
			continue
		}
		k := strings.ToLower(t)
		if seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, t)
	}
	return out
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
			if titles := meta.Titles(); len(titles) > 0 {
				p.rememberTitles(id, titles...)
				return titles[0]
			}
		}
	}
	return ""
}

// titlesFor returns the display title plus all known aliases so matching
// isn't limited to AniList's english title (e.g. "Gintama: THE VERY FINAL"
// vs the providers' "Gintama: The Final", which is AniList's romaji title).
func (p *Provider) titlesFor(ctx context.Context, id string) []string {
	title := p.titleFor(ctx, id)
	if title == "" {
		return nil
	}
	p.mu.RLock()
	aliases := append([]string(nil), p.aliases[id]...)
	p.mu.RUnlock()
	if len(aliases) == 0 {
		return []string{title}
	}
	seen := false
	for _, a := range aliases {
		if strings.EqualFold(a, title) {
			seen = true
			break
		}
	}
	if !seen {
		aliases = append([]string{title}, aliases...)
	}
	return aliases
}

// fallbackServersCache lazily initializes the cache so a zero-value Provider
// still caches.
func (p *Provider) fallbackServersCache() *cache.Cache[[]provider.Server] {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.fallbackCache == nil {
		p.fallbackCache = cache.New[[]provider.Server](500, fallbackTTL)
	}
	return p.fallbackCache
}

func (p *Provider) cachedFallback(episodeID string) ([]provider.Server, bool) {
	servers, ok := p.fallbackServersCache().Get(episodeID)
	if !ok {
		return nil, false
	}
	out := make([]provider.Server, len(servers))
	copy(out, servers)
	return out, true
}

func (p *Provider) storeFallback(episodeID string, servers []provider.Server) {
	cp := make([]provider.Server, len(servers))
	copy(cp, servers)
	p.fallbackServersCache().Put(episodeID, cp)
}

// ---------- AniList GraphQL ----------

type anilistMedia struct {
	ID    int `json:"id"`
	Title struct {
		English string `json:"english"`
		Romaji  string `json:"romaji"`
		Native  string `json:"native"`
	} `json:"title"`
	Synonyms   []string `json:"synonyms"`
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

// Titles returns every title AniList knows for the media, english/romaji
// first (searchable by the fallback providers), then synonyms and native.
func (m anilistMedia) Titles() []string {
	raw := make([]string, 0, 3+len(m.Synonyms))
	raw = append(raw, m.Title.English, m.Title.Romaji)
	raw = append(raw, m.Synonyms...)
	raw = append(raw, m.Title.Native)
	return uniqueTitles(raw)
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
	      id title { english romaji native } synonyms coverImage { large } format status seasonYear episodes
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
		p.rememberTitles(id, m.Titles()...)
		title := m.DisplayTitle()
		out = append(out, provider.SearchResult{
			ID:          id,
			Title:       title,
			Aliases:     provider.Aliases(title, m.Titles()...),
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
	    id title { english romaji native } synonyms coverImage { large } format seasonYear episodes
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

// anilistProvider reuses the dedicated anilist provider (and its shared
// client), so miruro's AniList-backed catalog doesn't hit AniList twice.
func (p *Provider) anilistProvider() *anilist.Provider {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.al == nil {
		p.al = anilist.NewProvider()
	}
	return p.al
}

// Catalog serves trending/popular/latest/upcoming/top lists from AniList,
// which works even when miruro.to itself is Cloudflare-blocked. Results are
// AniList-keyed, matching the provider's search fallback IDs.
func (p *Provider) Catalog(ctx context.Context, section string, opts url.Values) (provider.SearchPage, error) {
	page, err := p.anilistProvider().Catalog(ctx, section, opts)
	if err != nil {
		return provider.SearchPage{}, err
	}
	out := make([]provider.SearchResult, len(page.Results))
	for i, r := range page.Results {
		r.URL = pBaseWatch + r.ID
		out[i] = r
	}
	page.Results = out
	return page, nil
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
}

func (p *Provider) matchesCache() *cache.Cache[fallbackMatch] {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.matches == nil {
		p.matches = cache.New[fallbackMatch](1000, fallbackTTL)
	}
	return p.matches
}

func (p *Provider) cachedMatch(animeID string) (fallbackMatch, bool) {
	return p.matchesCache().Get(animeID)
}

func (p *Provider) storeMatch(animeID string, m fallbackMatch) {
	p.matchesCache().Put(animeID, m)
}

// maxAliasQueries bounds how many title variants are sent as search queries
// per fallback provider before giving up on finding a strict match.
const maxAliasQueries = 3

// gatherCandidates searches aniyan and aniwatch for titles and returns results
// whose titles are close enough to be the same show, best match first. Each
// candidate is scored against every known title alias (AniList's english,
// romaji, synonyms, native), and each provider is queried with successive
// aliases until a strict match appears. Titles that merely start with the
// query (e.g. "Doraemon (2005)" for "Doraemon") are kept as low-priority
// fallbacks after all strict matches.
func (p *Provider) gatherCandidates(ctx context.Context, titles []string) []fallbackCandidate {
	titles = uniqueTitles(titles)
	if len(titles) == 0 {
		return nil
	}
	var cands []fallbackCandidate
	idx := map[string]int{}
	add := func(source string, r provider.SearchResult) int {
		sc := candidateScore(titles, r.Title)
		if sc <= 0 {
			return 0
		}
		key := source + "|" + r.ID
		if i, ok := idx[key]; ok {
			if sc > cands[i].score {
				cands[i].score = sc
			}
			return cands[i].score
		}
		idx[key] = len(cands)
		cands = append(cands, fallbackCandidate{source: source, id: r.ID, title: r.Title, episodes: r.Episodes, score: sc})
		return sc
	}
	search := func(source string, prov fallbackProvider) {
		if prov == nil {
			return
		}
		for i, title := range titles {
			if i >= maxAliasQueries {
				break
			}
			pg, err := prov.Search(ctx, title, nil)
			if err != nil {
				continue
			}
			strict := false
			for _, r := range pg.Results {
				if add(source, r) >= 50 {
					strict = true
				}
			}
			if strict {
				return
			}
		}
	}
	search("aniyan", p.aniyanProvider())
	search("aniwatch", p.aniwatchProvider())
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

// candidateScore is the best score across all title aliases. Strict matches
// (>=50) win; prefix and season-mismatch tiers stay below 50 for
// playback-only fallbacks.
func candidateScore(titles []string, title string) int {
	best := 0
	for _, t := range titles {
		sc := titlematch.Score(t, title)
		if sc < 50 {
			sc = titlematch.PrefixScore(t, title)
		}
		if sc <= 0 && seasonMismatch(t, title) {
			// Below strict matches, like the prefix tier; only playback uses it.
			sc = 40
		}
		if sc > best {
			best = sc
		}
	}
	return best
}

// seasonMismatch reports whether a and b are the same series whose trailing
// "season N" numbering disagrees between metadata sources — AniList's
// "Gintama Season 3" is aniyan's "Gintama Season 4" — so a below-threshold
// candidate is still better than no match for playback.
func seasonMismatch(a, b string) bool {
	ta, na, ok := splitSeasonTail(titlematch.Norm(a))
	if !ok {
		return false
	}
	tb, nb, ok := splitSeasonTail(titlematch.Norm(b))
	if !ok || na == nb {
		return false
	}
	if len(ta) != len(tb) {
		return false
	}
	for i := range ta {
		if ta[i] != tb[i] {
			return false
		}
	}
	return true
}

// splitSeasonTail splits the normalized "gintama season 4" into [gintama] and
// 4. Only the "season|part N" form counts; unqualified titles never match.
// shortcut: roman numerals ("Gintama°") and "cour N" spellings are not handled.
func splitSeasonTail(norm string) (base []string, n int, ok bool) {
	toks := strings.Fields(norm)
	if len(toks) < 3 {
		return nil, 0, false
	}
	switch toks[len(toks)-2] {
	case "season", "seasons", "part", "parts":
	default:
		return nil, 0, false
	}
	n, err := strconv.Atoi(toks[len(toks)-1])
	if err != nil || n <= 0 {
		return nil, 0, false
	}
	return toks[:len(toks)-2], n, true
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
func (p *Provider) fallbackEpisodes(ctx context.Context, animeID string, titles []string) ([]provider.Episode, bool) {
	// Only strict title matches supply the episode list; prefix fallbacks
	// (e.g. "Doraemon (2005)" for "Doraemon") are reserved for playback.
	if m, ok := p.cachedMatch(animeID); ok && m.score >= 50 {
		if eps, err := p.episodesForMatch(ctx, m); err == nil && len(eps) > 0 {
			return eps, true
		}
	}
	tried := 0
	for _, c := range p.gatherCandidates(ctx, titles) {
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

// fallbackServers matches the AniList titles against aniyan and aniwatch and
// returns the servers of the best title match for the requested episode.
func (p *Provider) fallbackServers(ctx context.Context, animeID string, titles []string, epNum string) ([]provider.Server, error) {
	n, err := strconv.Atoi(epNum)
	if err != nil || n <= 0 {
		return nil, fmt.Errorf("invalid episode number %q", epNum)
	}
	if m, ok := p.cachedMatch(animeID); ok {
		if servers, ferr := p.serversForMatch(ctx, m, n); ferr == nil && len(servers) > 0 {
			return servers, nil
		}
	}
	var lastErr error
	tried := 0
	for _, c := range p.gatherCandidates(ctx, titles) {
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
	title := ""
	if len(titles) > 0 {
		title = titles[0]
	}
	return nil, fmt.Errorf("no matching title for %q", title)
}
