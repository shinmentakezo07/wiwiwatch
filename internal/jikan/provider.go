package jikan

import (
	"context"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"aniwatchproxy/internal/provider"
)

type Provider struct{ C *Client }

func NewProvider() *Provider { return &Provider{C: SharedClient()} }

func (p *Provider) Info() provider.Info {
	return provider.Info{
		Name:         "jikan",
		Capabilities: []string{"search", "catalog", "episodes", "metadata"},
	}
}

// sections maps the gateway's unified catalog sections to Jikan endpoints.
// Unknown sections fall back to the top-rated list.
var sections = map[string]string{
	"top":      "/top/anime",
	"trending": "/top/anime?filter=airing",
	"popular":  "/top/anime?filter=bypopularity",
	"latest":   "/seasons/now",
	"new":      "/anime?status=airing&sfw=true&order_by=start_date&sort=desc",
	"upcoming": "/seasons/upcoming",
}

type paginationT struct {
	HasNextPage bool `json:"has_next_page"`
}

type animeT struct {
	ID            int      `json:"mal_id"`
	Title         string   `json:"title"`
	TitleEng      string   `json:"title_english"`
	TitleJapanese string   `json:"title_japanese"`
	TitleSynonyms []string `json:"title_synonyms"`
	Titles        []struct {
		Type  string `json:"type"`
		Title string `json:"title"`
	} `json:"titles"`
	Type     string  `json:"type"`
	Status   string  `json:"status"`
	Episodes int     `json:"episodes"`
	Year     int     `json:"year"`
	Synopsis string  `json:"synopsis"`
	Images   imagesT `json:"images"`
	Aired    airedT  `json:"aired"`
	Genres   []struct {
		Name string `json:"name"`
	} `json:"genres"`
}

type imagesT struct {
	JPG struct {
		Large string `json:"large_image_url"`
	} `json:"jpg"`
}

type airedT struct {
	Prop struct {
		From struct {
			Year int `json:"year"`
		} `json:"from"`
	} `json:"prop"`
}

func (p *Provider) Search(ctx context.Context, q string, opts url.Values) (provider.SearchPage, error) {
	q = strings.TrimSpace(q)
	if q == "" {
		return provider.SearchPage{}, nil
	}
	// Pure-numeric queries are MAL IDs: resolve the anime directly so a direct
	// detail URL (/anime/jikan/<id>) can hydrate its metadata.
	if _, err := strconv.Atoi(q); err == nil {
		return p.searchByID(ctx, q)
	}
	page, perPage := provider.PageOpts(opts, 25)
	path := fmt.Sprintf("/anime?q=%s&sfw=true&page=%d&limit=%d", url.QueryEscape(q), page, perPage)
	return p.runPage(ctx, path, page, perPage)
}

// searchByID answers a numeric query with the single anime for that MAL ID.
func (p *Provider) searchByID(ctx context.Context, id string) (provider.SearchPage, error) {
	var out struct {
		Data animeT `json:"data"`
	}
	if err := p.C.GetJSON(ctx, "/anime/"+id, &out); err != nil {
		return provider.SearchPage{}, err
	}
	return provider.SearchPage{
		Results:    []provider.SearchResult{toResult(out.Data)},
		Page:       1,
		PerPage:    1,
		Total:      1,
		TotalPages: 1,
	}, nil
}

func (p *Provider) Catalog(ctx context.Context, section string, opts url.Values) (provider.SearchPage, error) {
	path, ok := sections[strings.ToLower(strings.TrimSpace(section))]
	if !ok {
		path = sections["top"]
	}
	page, perPage := provider.PageOpts(opts, 25)
	sep := "?"
	if strings.Contains(path, "?") {
		sep = "&"
	}
	return p.runPage(ctx, fmt.Sprintf("%s%spage=%d&limit=%d", path, sep, page, perPage), page, perPage)
}

func (p *Provider) runPage(ctx context.Context, path string, page, perPage int) (provider.SearchPage, error) {
	var out struct {
		Pagination paginationT `json:"pagination"`
		Data       []animeT    `json:"data"`
	}
	if err := p.C.GetJSON(ctx, path, &out); err != nil {
		return provider.SearchPage{}, err
	}
	results := make([]provider.SearchResult, 0, len(out.Data))
	for _, a := range out.Data {
		results = append(results, toResult(a))
	}
	return provider.SearchPage{
		Results: results,
		Page:    page,
		PerPage: perPage,
		HasMore: out.Pagination.HasNextPage,
		Total:   len(results),
	}, nil
}

func toResult(a animeT) provider.SearchResult {
	title := a.TitleEng
	if title == "" {
		title = a.Title
	}
	genres := make([]string, 0, len(a.Genres))
	for _, g := range a.Genres {
		genres = append(genres, g.Name)
	}
	candidates := make([]string, 0, 3+len(a.TitleSynonyms)+len(a.Titles))
	candidates = append(candidates, a.Title, a.TitleEng, a.TitleJapanese)
	candidates = append(candidates, a.TitleSynonyms...)
	for _, t := range a.Titles {
		candidates = append(candidates, t.Title)
	}
	return provider.SearchResult{
		ID:          strconv.Itoa(a.ID),
		Title:       title,
		Aliases:     provider.Aliases(title, candidates...),
		Image:       a.Images.JPG.Large,
		Format:      a.Type,
		Status:      formatStatus(a.Status),
		Year:        yearOf(a),
		Episodes:    a.Episodes,
		Description: stripHTML(a.Synopsis),
		Genres:      genres,
	}
}

// yearOf prefers the top-level year field, falling back to the aired date.
func yearOf(a animeT) int {
	if a.Year != 0 {
		return a.Year
	}
	return a.Aired.Prop.From.Year
}

func formatStatus(s string) string {
	switch s {
	case "Currently Airing":
		return "airing"
	case "Finished Airing":
		return "finished"
	case "Not yet aired":
		return "upcoming"
	default:
		return strings.ToLower(s)
	}
}

var brTag = regexp.MustCompile(`(?i)<br\s*/?>`)

// stripHTML removes MAL's <br /> and other tags from synopses.
func stripHTML(s string) string {
	if s == "" {
		return ""
	}
	s = brTag.ReplaceAllString(s, "\n")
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

// maxEpisodePages caps how many Jikan episode pages are fetched (100 episodes
// per page on Jikan v4, so this covers long series up to 3000 episodes).
const maxEpisodePages = 30

// Episodes returns MAL's episode list (titles only; no thumbnails), following
// Jikan's pagination up to maxEpisodePages so long series are complete.
func (p *Provider) Episodes(ctx context.Context, id string, opts url.Values) ([]provider.Episode, error) {
	num, err := strconv.Atoi(id)
	if err != nil {
		return nil, fmt.Errorf("jikan: bad id %q", id)
	}
	var eps []provider.Episode
	for page := 1; page <= maxEpisodePages; page++ {
		path := fmt.Sprintf("/anime/%d/episodes", num)
		if page > 1 {
			path += fmt.Sprintf("?page=%d", page)
		}
		var out struct {
			Pagination struct {
				LastVisiblePage int  `json:"last_visible_page"`
				HasNextPage     bool `json:"has_next_page"`
			} `json:"pagination"`
			Data []struct {
				MalID int    `json:"mal_id"`
				Title string `json:"title"`
			} `json:"data"`
		}
		if err := p.C.GetJSON(ctx, path, &out); err != nil {
			if page == 1 {
				return nil, err
			}
			return nil, fmt.Errorf("jikan: episodes page %d: %w", page, err)
		}
		for _, e := range out.Data {
			number := e.MalID
			if number == 0 {
				number = len(eps) + 1
			}
			title := e.Title
			if title == "" {
				title = fmt.Sprintf("Episode %d", number)
			}
			eps = append(eps, provider.Episode{
				Number: number,
				ID:     strconv.Itoa(number),
				Title:  title,
			})
		}
		if len(out.Data) == 0 {
			break
		}
		last := out.Pagination.LastVisiblePage
		if last > 0 {
			if page >= last {
				break
			}
		} else if !out.Pagination.HasNextPage {
			break
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	if eps == nil {
		eps = []provider.Episode{}
	}
	return eps, nil
}

// Servers and Stream are not supported: jikan is a metadata provider.
func (p *Provider) Servers(ctx context.Context, id string, opts url.Values) ([]provider.Server, error) {
	return nil, fmt.Errorf("jikan is a metadata provider; use a streaming provider (aniwatch, aniyan, miruro, reanime) for playback")
}

func (p *Provider) Stream(ctx context.Context, rawURL string, opts url.Values) provider.Source {
	return provider.Source{Type: "error", Error: "jikan is a metadata provider; use a streaming provider for playback"}
}
