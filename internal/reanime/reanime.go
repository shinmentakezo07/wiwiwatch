// Package reanime adapts reanime.cz to the gateway's normalized provider API.
//
// Flow observed in reanime.cz.har and re-verified live:
//
//	GET /watch/{slug}/__data.json?ep=N  → SvelteKit single-line devalue payload
//	                                       containing anime (anilist/mal ids) and
//	                                       the full episode list
//	GET /api/flix/{anilistId}/{ep}?mal={malId}
//	                                     → servers[] with serverName, dataType
//	                                       (sub/dub/s-sub/s-dub) and dataLink
//	                                       (a https://flixcloud.cc/e/{id}?v=N embed)
//
// reanime plays those dataLink URLs inside an iframe. flixcloud.cc sits behind
// a Cloudflare managed challenge and encrypts its HLS manifest with rotating
// WASM keys, so direct extraction is not attempted here: the embed URL is
// returned as an iframe source (with reanime's own autoplay parameters).
package reanime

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
	"strconv"
	"strings"
	"time"

	"aniwatchproxy/internal/aniwatch"
	"aniwatchproxy/internal/httpx"
	"aniwatchproxy/internal/provider"
)

const (
	DefaultBase = "https://reanime.cz"
	userAgent   = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/159.0.0.0 Safari/537.36"
)

type Client struct {
	Base      string
	HTTP      *http.Client
	UserAgent string
}

func NewClient() *Client {
	base := strings.TrimRight(os.Getenv("REANIME_BASE"), "/")
	if base == "" {
		base = DefaultBase
	}
	ua := os.Getenv("REANIME_UA")
	if ua == "" {
		ua = userAgent
	}
	return &Client{Base: base, HTTP: httpx.Client(20 * time.Second), UserAgent: ua}
}

type Provider struct{ C *Client }

func NewProvider() *Provider { return &Provider{C: NewClient()} }

func (p *Provider) Info() provider.Info {
	return provider.Info{
		Name:         "reanime",
		Capabilities: []string{"search", "catalog", "episodes", "servers", "sub", "dub", "iframe-embed"},
	}
}

// Search uses the SvelteKit search payload (/search/__data.json?q=…), whose
// page node holds initial.results[] with anime_id, anilist_id and title. The
// payload contains the whole result set, so pages are sliced locally.
func (p *Provider) Search(ctx context.Context, query string, opts url.Values) (provider.SearchPage, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return provider.SearchPage{Results: []provider.SearchResult{}, Page: 1}, nil
	}
	page, perPage := provider.PageOpts(opts, 50)
	body, err := p.get(ctx, "/search/__data.json", url.Values{"q": {query}})
	if err != nil {
		return provider.SearchPage{}, err
	}
	nodes, err := parseNodes(body)
	if err != nil {
		return provider.SearchPage{}, err
	}
	for _, m := range nodes {
		initial, ok := m["initial"].(map[string]any)
		if !ok {
			continue
		}
		raw, ok := initial["results"].([]any)
		if !ok {
			continue
		}
		out := make([]provider.SearchResult, 0, len(raw))
		for _, item := range raw {
			r, ok := item.(map[string]any)
			if !ok {
				continue
			}
			slug, _ := r["anime_id"].(string)
			if slug == "" {
				continue
			}
			title := titleFrom(r["title"])
			image := ""
			if cover, ok := r["cover_image"].(map[string]any); ok {
				if v, ok := cover["large"].(string); ok {
					image = v
				}
			}
			out = append(out, provider.SearchResult{
				ID:       slug,
				Title:    title,
				Aliases:  provider.Aliases(title, titlesFrom(r["title"])...),
				Slug:     slug,
				URL:      p.C.Base + "/anime/" + url.PathEscape(slug),
				Image:    image,
				Format:   str(r["format"]),
				Status:   str(r["status"]),
				Year:     toInt(r["season_year"]),
				Episodes: toInt(r["episodes"]),
				Genres:   stringSlice(r["genres"]),
			})
		}
		total := toInt(initial["total"])
		return provider.Paginate(out, page, perPage, total), nil
	}
	return provider.SearchPage{Results: []provider.SearchResult{}, Page: page, PerPage: perPage}, nil
}

// Catalog serves reanime's home payload (root __data.json): trending and
// latestAired lists.
func (p *Provider) Catalog(ctx context.Context, section string, opts url.Values) (provider.SearchPage, error) {
	page, perPage := provider.PageOpts(opts, 50)
	body, err := p.get(ctx, "/__data.json", nil)
	if err != nil {
		return provider.SearchPage{}, err
	}
	nodes, err := parseNodes(body)
	if err != nil {
		return provider.SearchPage{}, err
	}
	key := "trending"
	switch strings.ToLower(section) {
	case "latest":
		key = "latestAired"
	case "popular", "top", "upcoming", "new":
		key = "trending"
	}
	var raw []any
	for _, m := range nodes {
		if v, ok := m[key].([]any); ok {
			raw = v
			break
		}
	}
	all := make([]provider.SearchResult, 0, len(raw))
	for _, item := range raw {
		r, ok := item.(map[string]any)
		if !ok {
			continue
		}
		slug, _ := r["anime_id"].(string)
		if slug == "" {
			continue
		}
		image := ""
		if cover, ok := r["cover_image"].(map[string]any); ok {
			if v, ok := cover["large"].(string); ok {
				image = v
			}
		}
		title := titleFrom(r["title"])
		all = append(all, provider.SearchResult{
			ID:          slug,
			Title:       title,
			Aliases:     provider.Aliases(title, titlesFrom(r["title"])...),
			Slug:        slug,
			URL:         p.C.Base + "/anime/" + url.PathEscape(slug),
			Image:       image,
			Format:      str(r["format"]),
			Status:      str(r["status"]),
			Year:        toInt(r["season_year"]),
			Episodes:    toInt(r["episodes"]),
			Description: str(r["description"]),
			Genres:      stringSlice(r["genres"]),
		})
	}
	return provider.Paginate(all, page, perPage, len(all)), nil
}

func titleFrom(v any) string {
	titles := titlesFrom(v)
	if len(titles) == 0 {
		return ""
	}
	return titles[0]
}

func titlesFrom(v any) []string {
	m, ok := v.(map[string]any)
	if !ok {
		if s := str(v); s != "" {
			return []string{s}
		}
		return nil
	}
	out := make([]string, 0, 4)
	seen := map[string]bool{}
	for _, k := range []string{"english", "user_preferred", "romaji", "native"} {
		s := str(m[k])
		if s == "" {
			continue
		}
		key := strings.ToLower(s)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, s)
	}
	return out
}

func str(v any) string {
	s, _ := v.(string)
	return s
}

func stringSlice(v any) []string {
	arr, ok := v.([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(arr))
	for _, item := range arr {
		if s, ok := item.(string); ok && s != "" {
			out = append(out, s)
		}
	}
	return out
}

func (p *Provider) get(ctx context.Context, path string, query url.Values) ([]byte, error) {
	u := p.C.Base + path
	if len(query) > 0 {
		u += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", p.C.UserAgent)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Referer", p.C.Base+"/")
	resp, err := p.C.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("reanime %s: %s", path, provider.UpstreamError(resp.StatusCode, resp.Header.Get("Content-Type"), body))
	}
	return body, nil
}

// pageData fetches and decodes the watch page __data.json payload.
func (p *Provider) pageData(ctx context.Context, slug, ep string) (map[string]any, error) {
	q := url.Values{}
	if ep != "" {
		q.Set("ep", ep)
	}
	body, err := p.get(ctx, "/watch/"+url.PathEscape(slug)+"/__data.json", q)
	if err != nil {
		return nil, err
	}
	return parsePage(body)
}

func (p *Provider) Episodes(ctx context.Context, slug string, _ url.Values) ([]provider.Episode, error) {
	slug = strings.TrimSpace(slug)
	if slug == "" {
		return nil, errors.New("reanime: anime slug is required")
	}
	page, err := p.pageData(ctx, slug, "1")
	if err != nil {
		return nil, err
	}
	anime, _ := page["anime"].(map[string]any)
	if aid, _ := anime["anime_id"].(string); aid != "" {
		slug = aid
	}
	rawEps, ok := page["episodes"].([]any)
	if !ok {
		return nil, errors.New("reanime: episodes not found in __data.json")
	}
	out := make([]provider.Episode, 0, len(rawEps))
	for _, item := range rawEps {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if playable, ok := m["playable"].(bool); ok && !playable {
			continue
		}
		num := toInt(m["episode_number"])
		if num == 0 {
			num = toInt(m["number"])
		}
		title, _ := m["title"].(string)
		if title == "" {
			title = "Episode " + strconv.Itoa(num)
		}
		out = append(out, provider.Episode{
			Number: num,
			ID:     slug + ":" + strconv.Itoa(num),
			Title:  title,
			URL:    p.C.Base + "/watch/" + url.PathEscape(slug) + "?ep=" + strconv.Itoa(num),
		})
	}
	return out, nil
}

func splitEpisodeID(id string) (string, string, bool) {
	i := strings.LastIndex(id, ":")
	if i <= 0 || i == len(id)-1 {
		return "", "", false
	}
	return id[:i], id[i+1:], true
}

type flixServer struct {
	ID         string `json:"$id"`
	ServerName string `json:"serverName"`
	DataLink   string `json:"dataLink"`
	DataType   string `json:"dataType"`
	Softsub    bool   `json:"softsub"`
	Hardsub    bool   `json:"hardsub"`
}

type flixResponse struct {
	Success bool         `json:"success"`
	Servers []flixServer `json:"servers"`
}

// Servers takes Episode.ID ("{slug}:{episodeNumber}") and resolves it to the
// flixcloud embed links exposed by reanime's /api/flix endpoint.
func (p *Provider) Servers(ctx context.Context, episodeID string, _ url.Values) ([]provider.Server, error) {
	slug, ep, ok := splitEpisodeID(strings.TrimSpace(episodeID))
	if !ok {
		return nil, errors.New("reanime: episodeId must be <slug>:<episodeNumber>")
	}
	page, err := p.pageData(ctx, slug, ep)
	if err != nil {
		return nil, err
	}
	anime, _ := page["anime"].(map[string]any)
	if anime == nil {
		return nil, errors.New("reanime: anime metadata missing")
	}
	anilist := toInt(anime["anilist_id"])
	mal := toInt(anime["mal_id"])
	tmdb := toInt(anime["themoviedb_id"])
	if tmdb == 0 {
		tmdb = toInt(anime["tmdb_id"])
	}
	if anilist == 0 && mal == 0 && tmdb == 0 {
		return nil, errors.New("reanime: anime has no external ids to query flix")
	}
	q := url.Values{}
	if mal > 0 {
		q.Set("mal", strconv.Itoa(mal))
	}
	if anilist == 0 && tmdb > 0 {
		q.Set("tmdb", strconv.Itoa(tmdb))
		season := toInt(anime["tmdb_season"])
		if season == 0 {
			season = 1
		}
		q.Set("season", strconv.Itoa(season))
	}
	body, err := p.get(ctx, "/api/flix/"+strconv.Itoa(anilist)+"/"+url.PathEscape(ep), q)
	if err != nil {
		return nil, err
	}
	var resp flixResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("reanime: flix: %w", err)
	}
	if !resp.Success {
		return nil, errors.New("reanime: flix returned success=false")
	}
	out := make([]provider.Server, 0, len(resp.Servers))
	for _, s := range resp.Servers {
		if s.DataLink == "" {
			continue
		}
		typ := normalizeType(s.DataType)
		name := s.ServerName
		if name == "" {
			name = "HD"
		}
		out = append(out, provider.Server{
			Type:  typ,
			Track: s.DataType,
			Name:  name,
			URL:   s.DataLink,
		})
	}
	if len(out) == 0 {
		return nil, errors.New("reanime: no servers for this episode")
	}
	return out, nil
}

func normalizeType(t string) string {
	t = strings.ToLower(t)
	if strings.Contains(t, "dub") {
		return "dub"
	}
	return "sub"
}

// Stream handles reanime server links. flixcloud.cc links become iframe
// embeds (with reanime's own autoplay flags); other hosts go through the
// shared aniwatch resolver.
func (p *Provider) Stream(ctx context.Context, rawURL string, _ url.Values) provider.Source {
	out := provider.Source{Embed: rawURL, Type: "embed"}
	u, err := url.Parse(rawURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		out.Error = "invalid url"
		return out
	}
	switch strings.ToLower(u.Hostname()) {
	case "flixcloud.cc", "www.flixcloud.cc":
		out.Embed = withAutoplay(rawURL)
		return out
	}
	lowerPath := strings.ToLower(u.Path)
	if strings.Contains(lowerPath, ".m3u8") {
		out.Source, out.Type = rawURL, "hls"
		return out
	}
	if strings.Contains(lowerPath, ".mp4") {
		out.Source, out.Type = rawURL, "mp4"
		return out
	}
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

// withAutoplay mirrors reanime's own iframe URL decoration for flixcloud.
func withAutoplay(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return rawURL
	}
	q := u.Query()
	q.Set("autoPlay", "true")
	q.Set("skI", "false")
	q.Set("skO", "false")
	q.Set("project_r_ts", strconv.FormatInt(time.Now().UnixMilli(), 10))
	u.RawQuery = q.Encode()
	return u.String()
}

// ---------- SvelteKit __data.json (single-line devalue) ----------

// parseNodes decodes every "data" node in a SvelteKit __data.json payload
// (single JSON document, optionally streamed across lines).
func parseNodes(body []byte) ([]map[string]any, error) {
	var root struct {
		Type  string            `json:"type"`
		Nodes []json.RawMessage `json:"nodes"`
	}
	err := json.Unmarshal(body, &root)
	if err != nil {
		// Streamed payload: the first line is a complete JSON document.
		line := strings.TrimSpace(string(body))
		if i := strings.IndexByte(line, '\n'); i >= 0 {
			line = strings.TrimSpace(line[:i])
		}
		if err2 := json.Unmarshal([]byte(line), &root); err2 != nil {
			return nil, fmt.Errorf("reanime: __data.json: %w", err)
		}
	}
	out := make([]map[string]any, 0, len(root.Nodes))
	for _, raw := range root.Nodes {
		trim := strings.TrimSpace(string(raw))
		if trim == "" || trim == "null" {
			continue
		}
		var n struct {
			Type string `json:"type"`
			Data []any  `json:"data"`
		}
		if json.Unmarshal(raw, &n) != nil || n.Type != "data" || len(n.Data) == 0 {
			continue
		}
		val := resolveValue(n.Data[0], n.Data, 0)
		if m, ok := val.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out, nil
}

func parsePage(body []byte) (map[string]any, error) {
	nodes, err := parseNodes(body)
	if err != nil {
		return nil, err
	}
	for _, m := range nodes {
		if _, ok := m["episodes"]; !ok {
			continue
		}
		if _, ok := m["anime"]; !ok {
			continue
		}
		return m, nil
	}
	return nil, errors.New("reanime: page data not found in __data.json")
}

func resolveValue(v any, data []any, depth int) any {
	if depth > 300 {
		return nil
	}
	switch t := v.(type) {
	case []any:
		out := make([]any, len(t))
		for i := range t {
			out[i] = resolveSlot(t[i], data, depth+1)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, val := range t {
			out[k] = resolveSlot(val, data, depth+1)
		}
		return out
	default:
		return v
	}
}

func resolveSlot(v any, data []any, depth int) any {
	if depth > 300 {
		return nil
	}
	if f, ok := v.(float64); ok {
		i := int(f)
		if i < 0 || i >= len(data) {
			return nil
		}
		return resolveValue(data[i], data, depth+1)
	}
	return resolveValue(v, data, depth+1)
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
