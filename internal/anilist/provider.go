package anilist

import (
	"context"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"aniwatchproxy/internal/provider"
)

type Provider struct{ C *Client }

func NewProvider() *Provider { return &Provider{C: SharedClient()} }

func (p *Provider) Info() provider.Info {
	return provider.Info{
		Name:         "anilist",
		Capabilities: []string{"search", "catalog", "episodes", "metadata"},
	}
}

// sections maps the gateway's unified catalog sections to AniList GraphQL
// sorts and status filters. Unknown sections fall back to the top-rated list.
var sections = map[string]struct{ sort, status string }{
	"trending": {"TRENDING_DESC", ""},
	"top":      {"SCORE_DESC", ""},
	"popular":  {"POPULARITY_DESC", ""},
	"latest":   {"SCORE_DESC", "RELEASING"},
	"new":      {"START_DATE_DESC", "RELEASING"},
	"upcoming": {"POPULARITY_DESC", "NOT_YET_RELEASED"},
}

type pageInfoT struct {
	Total       int  `json:"total"`
	PerPage     int  `json:"perPage"`
	CurrentPage int  `json:"currentPage"`
	HasNextPage bool `json:"hasNextPage"`
}

type mediaT struct {
	ID    int `json:"id"`
	Title struct {
		Romaji        string `json:"romaji"`
		English       string `json:"english"`
		Native        string `json:"native"`
		UserPreferred string `json:"userPreferred"`
	} `json:"title"`
	Synonyms   []string `json:"synonyms"`
	CoverImage struct {
		ExtraLarge string `json:"extraLarge"`
	} `json:"coverImage"`
	Format      string   `json:"format"`
	Status      string   `json:"status"`
	SeasonYear  int      `json:"seasonYear"`
	Episodes    int      `json:"episodes"`
	Description string   `json:"description"`
	Genres      []string `json:"genres"`
}

const mediaFields = `id title{romaji english native userPreferred} synonyms coverImage{extraLarge} format status seasonYear episodes description genres`

// searchQuery is shared by Search and Catalog; only the variables differ.
const searchQuery = `query ($page:Int,$perPage:Int,$search:String,$sort:[MediaSort],$status:MediaStatus){
  Page(page:$page,perPage:$perPage){
    pageInfo{total perPage currentPage hasNextPage}
    media(search:$search,type:ANIME,sort:$sort,status:$status,isAdult:false){
      ` + mediaFields + `
    }
  }
}`

func (p *Provider) Search(ctx context.Context, q string, opts url.Values) (provider.SearchPage, error) {
	q = strings.TrimSpace(q)
	if q == "" {
		return provider.SearchPage{}, nil
	}
	// Pure-numeric queries are AniList media IDs: resolve directly so a direct
	// detail URL (/anime/anilist/<id>) can hydrate its metadata and find streamers.
	if id, err := strconv.Atoi(q); err == nil {
		return p.searchByID(ctx, id)
	}
	page, perPage := provider.PageOpts(opts, 50)
	vars := map[string]any{
		"page": page, "perPage": perPage, "search": q,
		"sort": []string{"SEARCH_MATCH"},
	}
	return p.runPage(ctx, searchQuery, vars, page)
}

const byIDQuery = `query ($id:Int){ Media(id:$id){ ` + mediaFields + ` } }`

// searchByID answers a numeric query with the single media for that AniList ID.
func (p *Provider) searchByID(ctx context.Context, id int) (provider.SearchPage, error) {
	var out struct {
		Media *mediaT `json:"Media"`
	}
	if err := p.C.Query(ctx, byIDQuery, map[string]any{"id": id}, &out); err != nil {
		return provider.SearchPage{}, err
	}
	if out.Media == nil {
		return provider.SearchPage{Page: 1, PerPage: 1}, nil
	}
	return provider.SearchPage{
		Results:    []provider.SearchResult{toResult(*out.Media)},
		Page:       1,
		PerPage:    1,
		Total:      1,
		TotalPages: 1,
	}, nil
}

func (p *Provider) Catalog(ctx context.Context, section string, opts url.Values) (provider.SearchPage, error) {
	sec := sections[strings.ToLower(strings.TrimSpace(section))]
	if sec.sort == "" {
		sec = sections["top"]
	}
	page, perPage := provider.PageOpts(opts, 50)
	vars := map[string]any{
		"page": page, "perPage": perPage,
		"sort": []string{sec.sort},
	}
	if sec.status != "" {
		vars["status"] = sec.status
	}
	return p.runPage(ctx, searchQuery, vars, page)
}

func (p *Provider) runPage(ctx context.Context, query string, vars map[string]any, page int) (provider.SearchPage, error) {
	var out struct {
		Page struct {
			PageInfo pageInfoT `json:"pageInfo"`
			Media    []mediaT  `json:"media"`
		} `json:"Page"`
	}
	if err := p.C.Query(ctx, query, vars, &out); err != nil {
		return provider.SearchPage{}, err
	}
	results := make([]provider.SearchResult, 0, len(out.Page.Media))
	for _, m := range out.Page.Media {
		results = append(results, toResult(m))
	}
	totalPages := 0
	if out.Page.PageInfo.PerPage > 0 {
		totalPages = (out.Page.PageInfo.Total + out.Page.PageInfo.PerPage - 1) / out.Page.PageInfo.PerPage
	}
	return provider.SearchPage{
		Results:    results,
		Page:       vars["page"].(int),
		PerPage:    out.Page.PageInfo.PerPage,
		HasMore:    out.Page.PageInfo.HasNextPage,
		Total:      out.Page.PageInfo.Total,
		TotalPages: totalPages,
	}, nil
}

func toResult(m mediaT) provider.SearchResult {
	title := m.Title.English
	if title == "" {
		title = m.Title.Romaji
	}
	if title == "" {
		title = m.Title.UserPreferred
	}
	if title == "" {
		title = m.Title.Native
	}
	candidates := make([]string, 0, 4+len(m.Synonyms))
	candidates = append(candidates, m.Title.Romaji, m.Title.English, m.Title.UserPreferred)
	candidates = append(candidates, m.Synonyms...)
	candidates = append(candidates, m.Title.Native)
	return provider.SearchResult{
		ID:          strconv.Itoa(m.ID),
		Title:       title,
		Aliases:     provider.Aliases(title, candidates...),
		Image:       m.CoverImage.ExtraLarge,
		Format:      m.Format,
		Status:      formatStatus(m.Status),
		Year:        m.SeasonYear,
		Episodes:    m.Episodes,
		Description: stripHTML(m.Description),
		Genres:      m.Genres,
	}
}

func formatStatus(s string) string {
	switch s {
	case "FINISHED":
		return "finished"
	case "RELEASING":
		return "airing"
	case "NOT_YET_RELEASED":
		return "upcoming"
	case "CANCELLED":
		return "cancelled"
	case "HIATUS":
		return "hiatus"
	default:
		return strings.ToLower(s)
	}
}

// stripHTML removes AniList's <br> and <i> markup from descriptions.
func stripHTML(s string) string {
	if s == "" {
		return ""
	}
	s = strings.ReplaceAll(s, "<br>", "\n")
	var b strings.Builder
	inTag := false
	for _, r := range s {
		switch {
		case r == '<':
			inTag = true
		case r == '>':
			inTag = false
		case !inTag:
			b.WriteRune(r)
		}
	}
	return strings.TrimSpace(b.String())
}

// Episodes returns the episode list. AniList only knows streaming episode
// titles for some anime; otherwise it falls back to 1..N numbering.
func (p *Provider) Episodes(ctx context.Context, id string, opts url.Values) ([]provider.Episode, error) {
	num, err := strconv.Atoi(id)
	if err != nil {
		return nil, fmt.Errorf("anilist: bad id %q", id)
	}
	query := `query ($id:Int){
	  Media(id:$id,type:ANIME){
	    episodes
	    streamingEpisodes{ title thumbnail }
	  }
	}`
	var out struct {
		Media struct {
			Episodes          int `json:"episodes"`
			StreamingEpisodes []struct {
				Title     string `json:"title"`
				Thumbnail string `json:"thumbnail"`
			} `json:"streamingEpisodes"`
		} `json:"Media"`
	}
	if err := p.C.Query(ctx, query, map[string]any{"id": num}, &out); err != nil {
		return nil, err
	}
	n := out.Media.Episodes
	if len(out.Media.StreamingEpisodes) > 0 {
		n = len(out.Media.StreamingEpisodes)
	}
	if n <= 0 {
		return []provider.Episode{}, nil
	}
	eps := make([]provider.Episode, 0, n)
	for i := 1; i <= n; i++ {
		title := fmt.Sprintf("Episode %d", i)
		image := ""
		if i <= len(out.Media.StreamingEpisodes) {
			se := out.Media.StreamingEpisodes[i-1]
			if t := episodeTitle(se.Title); t != "" {
				title = t
			}
			image = se.Thumbnail
		}
		eps = append(eps, provider.Episode{Number: i, ID: strconv.Itoa(i), Title: title, Image: image})
	}
	return eps, nil
}

// episodeTitle trims AniList's "Episode N - Title" prefix.
func episodeTitle(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.Index(s, " - "); i >= 0 {
		if _, err := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(strings.ToLower(s[:i]), "episode"))); err == nil {
			return strings.TrimSpace(s[i+3:])
		}
	}
	return s
}

// Servers and Stream are not supported: AniList is a metadata provider.
// The frontend should resolve playback through a streaming provider instead.
func (p *Provider) Servers(ctx context.Context, id string, opts url.Values) ([]provider.Server, error) {
	return nil, fmt.Errorf("anilist is a metadata provider; use a streaming provider (aniwatch, aniyan, miruro, reanime) for playback")
}

func (p *Provider) Stream(ctx context.Context, rawURL string, opts url.Values) provider.Source {
	return provider.Source{Type: "error", Error: "anilist is a metadata provider; use a streaming provider for playback"}
}
