// Package aniyan adapts aniyan.to to the gateway's normalized provider API.
//
// aniyan.to is a server-rendered catalog with three public JSON endpoints:
//
//	GET /data/anime?slug={slug}      → anime metadata + chapters (episodes)
//	GET /data/servers?chapter={id}   → servers grouped by audio type
//	GET /api/me                      → session (not needed for playback)
//
// Every server link points at a megaplay.buzz stream URL, so playback
// resolution is delegated to the shared aniwatch resolver.
package aniyan

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"aniwatchproxy/internal/aniwatch"
	"aniwatchproxy/internal/httpx"
	"aniwatchproxy/internal/provider"
)

const (
	DefaultBase = "https://aniyan.to"
	userAgent   = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/159.0.0.0 Safari/537.36"
)

type Client struct {
	Base      string
	HTTP      *http.Client
	UserAgent string
}

func NewClient() *Client {
	base := strings.TrimRight(os.Getenv("ANIYAN_BASE"), "/")
	if base == "" {
		base = DefaultBase
	}
	ua := os.Getenv("ANIYAN_UA")
	if ua == "" {
		ua = userAgent
	}
	return &Client{Base: base, HTTP: httpx.Client(20 * time.Second), UserAgent: ua}
}

type Provider struct{ C *Client }

func NewProvider() *Provider { return &Provider{C: NewClient()} }

func (p *Provider) Info() provider.Info {
	return provider.Info{
		Name:         "aniyan",
		Capabilities: []string{"search", "catalog", "episodes", "servers", "resolve", "sub", "dub", "hls", "mp4", "iframe-fallback"},
	}
}

type genre struct {
	Slug string `json:"slug"`
	Name string `json:"name"`
}

type suggestAnime struct {
	ID               int     `json:"id"`
	Slug             string  `json:"slug"`
	Title            string  `json:"title"`
	Poster           string  `json:"poster"`
	Type             string  `json:"type"`
	Status           string  `json:"status"`
	Year             int     `json:"year"`
	EpCount          int     `json:"ep_count"`
	ShortDescription string  `json:"short_description"`
	Genres           []genre `json:"genres"`
}

// Search queries aniyan's catalog autocomplete. Results use the slug as ID;
// pagination is applied client-side because /data/suggest returns a single list.
func (p *Provider) Search(ctx context.Context, query string, opts url.Values) (provider.SearchPage, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return provider.SearchPage{Results: []provider.SearchResult{}, Page: 1}, nil
	}
	page, perPage := provider.PageOpts(opts, 50)
	var resp struct {
		Anime []suggestAnime `json:"anime"`
	}
	if err := p.getJSON(ctx, "/data/suggest", url.Values{"q": {query}}, &resp); err != nil {
		return provider.SearchPage{}, err
	}
	out := make([]provider.SearchResult, 0, len(resp.Anime))
	for _, a := range resp.Anime {
		if a.Slug == "" {
			continue
		}
		genres := make([]string, 0, len(a.Genres))
		for _, g := range a.Genres {
			if g.Name != "" {
				genres = append(genres, g.Name)
			}
		}
		out = append(out, provider.SearchResult{
			ID:          a.Slug,
			Title:       a.Title,
			Slug:        a.Slug,
			URL:         p.C.Base + "/anime/" + url.PathEscape(a.Slug),
			Image:       a.Poster,
			Format:      a.Type,
			Status:      a.Status,
			Year:        a.Year,
			Episodes:    a.EpCount,
			Description: a.ShortDescription,
			Genres:      genres,
		})
	}
	return provider.Paginate(out, page, perPage, len(out)), nil
}

func (p *Provider) getJSON(ctx context.Context, path string, query url.Values, out any) error {
	u := p.C.Base + path
	if len(query) > 0 {
		u += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", p.C.UserAgent)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Referer", p.C.Base+"/")
	resp, err := p.C.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("aniyan %s: %s", path, provider.UpstreamError(resp.StatusCode, resp.Header.Get("Content-Type"), body))
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("aniyan %s: %w", path, err)
	}
	return nil
}

type chapter struct {
	ID            int    `json:"id"`
	ChapterNumber string `json:"chapter_number"`
	Title         string `json:"title"`
	IsSub         int    `json:"is_sub"`
	IsDub         int    `json:"is_dub"`
}

type animeResponse struct {
	Anime json.RawMessage `json:"anime"`
	Slug  string          `json:"slug"`
}

// Episodes accepts the aniyan anime slug (e.g. "naruto-eybxz").
func (p *Provider) Episodes(ctx context.Context, slug string, _ url.Values) ([]provider.Episode, error) {
	slug = strings.TrimSpace(slug)
	if slug == "" {
		return nil, errors.New("aniyan: anime slug is required")
	}
	var resp animeResponse
	if err := p.getJSON(ctx, "/data/anime", url.Values{"slug": {slug}}, &resp); err != nil {
		return nil, err
	}
	if len(resp.Anime) == 0 || string(resp.Anime) == "null" {
		return nil, errors.New("aniyan: anime not found")
	}
	// /data/anime usually returns one anime object, but some slugs return a list.
	var one struct {
		Slug     string    `json:"slug"`
		Chapters []chapter `json:"chapters"`
	}
	if err := json.Unmarshal(resp.Anime, &one); err != nil {
		var many []struct {
			Slug     string    `json:"slug"`
			Chapters []chapter `json:"chapters"`
		}
		if err2 := json.Unmarshal(resp.Anime, &many); err2 != nil || len(many) == 0 {
			return nil, errors.New("aniyan: anime not found")
		}
		// Prefer the entry matching the requested slug.
		one = struct {
			Slug     string    `json:"slug"`
			Chapters []chapter `json:"chapters"`
		}{}
		for _, m := range many {
			if m.Slug == slug {
				one.Slug, one.Chapters = m.Slug, m.Chapters
				break
			}
		}
		if one.Slug == "" {
			one.Slug, one.Chapters = many[0].Slug, many[0].Chapters
		}
	}
	if one.Slug == "" {
		one.Slug = slug
	}
	out := make([]provider.Episode, 0, len(one.Chapters))
	for _, ch := range one.Chapters {
		num := 0
		if n, err := strconv.ParseFloat(strings.TrimSpace(ch.ChapterNumber), 64); err == nil {
			num = int(math.Round(n))
		}
		title := ch.Title
		if title == "" {
			title = "Episode " + ch.ChapterNumber
		}
		out = append(out, provider.Episode{
			Number: num,
			ID:     strconv.Itoa(ch.ID),
			Title:  title,
			URL:    p.C.Base + "/watch/" + url.PathEscape(one.Slug) + "/" + url.PathEscape(ch.ChapterNumber),
		})
	}
	return out, nil
}

// Catalog serves aniyan's home lists (trending, popular, latest, upcoming,
// new, top). The home payload contains every referenced anime inline.
func (p *Provider) Catalog(ctx context.Context, section string, opts url.Values) (provider.SearchPage, error) {
	page, perPage := provider.PageOpts(opts, 50)
	var resp struct {
		Lists map[string][]int `json:"lists"`
		Anime []suggestAnime   `json:"anime"`
	}
	if err := p.getJSON(ctx, "/data/home", nil, &resp); err != nil {
		return provider.SearchPage{}, err
	}
	listKey := map[string]string{
		"trending":  "trending",
		"popular":   "top_week",
		"latest":    "latest_episode",
		"upcoming":  "upcoming",
		"new":       "new_release",
		"top":       "top_day",
		"completed": "just_completed",
	}[strings.ToLower(section)]
	if listKey == "" {
		listKey = "trending"
	}
	byID := make(map[int]suggestAnime, len(resp.Anime))
	for _, a := range resp.Anime {
		byID[a.ID] = a
	}
	all := make([]provider.SearchResult, 0, len(resp.Lists[listKey]))
	for _, id := range resp.Lists[listKey] {
		a, ok := byID[id]
		if !ok || a.Slug == "" {
			continue
		}
		genres := make([]string, 0, len(a.Genres))
		for _, g := range a.Genres {
			if g.Name != "" {
				genres = append(genres, g.Name)
			}
		}
		all = append(all, provider.SearchResult{
			ID:          a.Slug,
			Title:       a.Title,
			Slug:        a.Slug,
			URL:         p.C.Base + "/anime/" + url.PathEscape(a.Slug),
			Image:       a.Poster,
			Format:      a.Type,
			Status:      a.Status,
			Year:        a.Year,
			Episodes:    a.EpCount,
			Description: a.ShortDescription,
			Genres:      genres,
		})
	}
	return provider.Paginate(all, page, perPage, len(all)), nil
}

type serverEntry struct {
	Name string `json:"name"`
	Link string `json:"link"`
}

type serversResponse struct {
	Servers map[string][]serverEntry `json:"servers"`
}

// Servers takes the chapter id returned as Episode.ID by Episodes.
func (p *Provider) Servers(ctx context.Context, chapterID string, _ url.Values) ([]provider.Server, error) {
	chapterID = strings.TrimSpace(chapterID)
	if chapterID == "" {
		return nil, errors.New("aniyan: chapter id is required")
	}
	var resp serversResponse
	if err := p.getJSON(ctx, "/data/servers", url.Values{"chapter": {chapterID}}, &resp); err != nil {
		return nil, err
	}
	keys := make([]string, 0, len(resp.Servers))
	for k := range resp.Servers {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]provider.Server, 0)
	for _, track := range keys {
		typ := normalizeTrack(track)
		for _, s := range resp.Servers[track] {
			if s.Link == "" {
				continue
			}
			name := s.Name
			if typ != track { // keep hsub/raw distinguishable in the UI
				name = track + " · " + name
			}
			out = append(out, provider.Server{Type: typ, Track: track, Name: name, URL: s.Link})
		}
	}
	return out, nil
}

func normalizeTrack(track string) string {
	switch strings.ToLower(track) {
	case "dub":
		return "dub"
	case "sub", "hsub", "raw":
		return "sub"
	default:
		return strings.ToLower(track)
	}
}

// Stream resolves aniyan's megaplay.buzz links (and any other known embed
// host) through the shared aniwatch resolver.
func (p *Provider) Stream(ctx context.Context, rawURL string, _ url.Values) provider.Source {
	u, err := url.Parse(rawURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return provider.Source{Embed: rawURL, Type: "embed", Error: "invalid url"}
	}
	src := aniwatch.ResolveSource(ctx, rawURL)
	out := provider.Source{Source: src.Source, Type: src.Type, Embed: src.Embed, Error: src.Error}
	if src.Referer != "" {
		out.Headers = map[string]string{"Referer": src.Referer}
	}
	for _, t := range src.Tracks {
		out.Tracks = append(out.Tracks, provider.Track{File: t.File, Label: t.Label, Kind: t.Kind, Default: t.Default})
	}
	return out
}
