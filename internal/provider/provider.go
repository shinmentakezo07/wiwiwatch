// Package provider defines the normalized contracts every streaming backend
// (aniwatch, miruro, …) is adapted to. The HTTP gateway only talks to this
// interface, so a frontend picks a backend by name and gets the same shapes.
package provider

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// UpstreamError formats a non-200 upstream response without dumping raw HTML
// challenge pages into API errors.
func UpstreamError(status int, contentType string, body []byte) string {
	ct := strings.ToLower(contentType)
	text := strings.ToLower(string(body))
	isHTML := strings.Contains(ct, "text/html") || strings.Contains(text, "<html") || strings.Contains(text, "<!doctype")
	if isHTML {
		if status == http.StatusForbidden && (strings.Contains(text, "cloudflare") || strings.Contains(text, "just a moment") || strings.Contains(text, "attention required")) {
			return "HTTP 403 (Cloudflare challenge; upstream blocked this server)"
		}
		return fmt.Sprintf("HTTP %d (HTML response instead of data)", status)
	}
	snippet := strings.Join(strings.Fields(string(body)), " ")
	if len(snippet) > 120 {
		snippet = snippet[:120] + "…"
	}
	if snippet == "" {
		return fmt.Sprintf("HTTP %d", status)
	}
	return fmt.Sprintf("HTTP %d: %s", status, snippet)
}

type Episode struct {
	Number int    `json:"number"`
	ID     string `json:"id"`
	Title  string `json:"title"`
	URL    string `json:"url,omitempty"`
	// Image is an optional per-episode thumbnail. Most providers don't supply
	// one; AniList exposes it via streamingEpisodes.thumbnail.
	Image string `json:"image,omitempty"`
}

type Server struct {
	// Type is the normalized audio/subtitle variant: "sub" or "dub".
	Type string `json:"type"`
	// Track keeps the provider's original track name (e.g. "ssub", "dub").
	Track   string            `json:"track,omitempty"`
	Name    string            `json:"name"`
	URL     string            `json:"url"`
	Headers map[string]string `json:"headers,omitempty"`
}

type Track struct {
	File    string `json:"file"`
	Label   string `json:"label"`
	Kind    string `json:"kind"`
	Default bool   `json:"default,omitempty"`
}

// Source is the playback result. Type is "hls", "mp4" or "embed".
type Source struct {
	Source  string            `json:"source,omitempty"`
	Type    string            `json:"type"`
	Tracks  []Track           `json:"tracks,omitempty"`
	Embed   string            `json:"embed,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
	// Query holds provider-mandated query params for HLS media requests
	// (e.g. miruro "bee"'s skip token); the player relays them to /api/hls.
	Query map[string][]string `json:"query,omitempty"`
	Error string              `json:"error,omitempty"`
}

// Info describes a provider for /api/providers.
type Info struct {
	Name         string   `json:"name"`
	Capabilities []string `json:"capabilities"`
}

// SearchResult is one catalog hit. ID is the value to pass to
// /api/{provider}/episodes/{id}; Slug/URL are informational.
type SearchResult struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	// Aliases holds alternate titles (romaji, english, synonyms, native) a
	// provider knows for the same work. It is internal metadata for unified
	// grouping, ranking and search expansion, not part of the wire format.
	Aliases     []string `json:"-"`
	Slug        string   `json:"slug,omitempty"`
	URL         string   `json:"url,omitempty"`
	Image       string   `json:"image,omitempty"`
	Format      string   `json:"format,omitempty"`
	Status      string   `json:"status,omitempty"`
	Year        int      `json:"year,omitempty"`
	Episodes    int      `json:"episodes,omitempty"`
	Description string   `json:"description,omitempty"`
	Genres      []string `json:"genres,omitempty"`
}

// Titles returns the display title followed by its aliases, trimmed and
// deduped case-insensitively.
func (r SearchResult) Titles() []string {
	out := make([]string, 0, 1+len(r.Aliases))
	seen := map[string]bool{}
	for _, t := range append([]string{r.Title}, r.Aliases...) {
		t = strings.TrimSpace(t)
		if t == "" {
			continue
		}
		key := strings.ToLower(t)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, t)
	}
	return out
}

// Aliases builds a SearchResult.Aliases list: trimmed, deduped
// case-insensitively and excluding the primary title.
func Aliases(primary string, candidates ...string) []string {
	primary = strings.TrimSpace(primary)
	seen := map[string]bool{}
	if primary != "" {
		seen[strings.ToLower(primary)] = true
	}
	out := make([]string, 0, len(candidates))
	for _, c := range candidates {
		c = strings.TrimSpace(c)
		if c == "" {
			continue
		}
		key := strings.ToLower(c)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, c)
	}
	return out
}

// SearchPage is one page of search results plus paging metadata.
type SearchPage struct {
	Results    []SearchResult `json:"results"`
	Page       int            `json:"page"`
	PerPage    int            `json:"perPage,omitempty"`
	HasMore    bool           `json:"hasMore"`
	Total      int            `json:"total,omitempty"`
	TotalPages int            `json:"totalPages,omitempty"`
	NextCursor string         `json:"nextCursor,omitempty"`
}

// maxPage caps page numbers so (page-1)*perPage can never overflow and
// upstreams never receive absurd page values.
const maxPage = 10000

// PageOpts reads page/per_page from opts. Defaults: page 1, per_page 12;
// page is clamped to [1, maxPage] and per_page to [1, maxPerPage].
func PageOpts(opts url.Values, maxPerPage int) (page, perPage int) {
	page, perPage = 1, 12
	if opts == nil {
		return page, perPage
	}
	if v := opts.Get("page"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			if n > maxPage {
				n = maxPage
			}
			page = n
		}
	}
	if v := opts.Get("per_page"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			perPage = n
		}
	}
	if maxPerPage > 0 && perPage > maxPerPage {
		perPage = maxPerPage
	}
	return page, perPage
}

// Paginate slices an already-fetched result list into a SearchPage.
func Paginate(all []SearchResult, page, perPage, total int) SearchPage {
	if page < 1 {
		page = 1
	}
	if perPage < 1 {
		perPage = 12
	}
	if total < len(all) {
		total = len(all)
	}
	// Guard against (page-1)*perPage and start+perPage overflowing on huge
	// page/perPage values: anything past the end is simply an empty page.
	start := len(all)
	if page == 1 {
		start = 0
	} else if page-1 <= len(all)/perPage {
		start = (page - 1) * perPage
	}
	if start > len(all) {
		start = len(all)
	}
	end := start + perPage
	if end < start || end > len(all) {
		end = len(all)
	}
	results := make([]SearchResult, end-start)
	copy(results, all[start:end])
	totalPages := 0
	if len(all) > 0 {
		totalPages = (len(all)-1)/perPage + 1
	}
	return SearchPage{
		Results:    results,
		Page:       page,
		PerPage:    perPage,
		HasMore:    end < len(all),
		Total:      total,
		TotalPages: totalPages,
	}
}

// Provider is implemented by each upstream adapter. opts carries provider
// specific query parameters (e.g. miruro's "slug").
type Provider interface {
	Info() Info
	Search(ctx context.Context, query string, opts url.Values) (SearchPage, error)
	Catalog(ctx context.Context, section string, opts url.Values) (SearchPage, error)
	Episodes(ctx context.Context, id string, opts url.Values) ([]Episode, error)
	Servers(ctx context.Context, id string, opts url.Values) ([]Server, error)
	Stream(ctx context.Context, rawURL string, opts url.Values) Source
}
