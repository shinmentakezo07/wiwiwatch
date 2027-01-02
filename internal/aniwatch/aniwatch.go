// Package aniwatch adapts the public aniwatchtv.ro REST API and resolves
// third-party embed servers (megaplay, kisskh) into direct video sources.
package aniwatch

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"aniwatchproxy/internal/httpx"
)

// Base is the site's JSON API root; a var so tests can point it at httptest.
var Base = "https://aniwatchtv.ro/wp-json/v1/otakuthemes/"

const (
	Referer   = "https://aniwatchtv.ro/"
	UserAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/159.0.0.0 Safari/537.36"
)

var (
	apiClient  = httpx.Client(20 * time.Second)
	epAnchorRe = regexp.MustCompile(`(?is)<a\b([^>]*\bclass\s*=\s*"[^"]*\bep-item\b[^"]*"[^>]*)>`)
	serverRe   = regexp.MustCompile(`(?is)<div\b([^>]*\bclass\s*=\s*"[^"]*\bserver-item\b[^"]*"[^>]*)>`)
	payloadRe  = regexp.MustCompile(`(?is)<script\b[^>]*\bid\s*=\s*"player-payload"[^>]*>(.*?)</script>`)
	megaFileRe = regexp.MustCompile(`file:\s*"([^"]+)"`)

	buzzIDRe      = regexp.MustCompile(`(?is)\bid\s*=\s*"megaplay-player"[^>]*\bdata-id\s*=\s*"(\d+)"`)
	buzzAnyIDRe   = regexp.MustCompile(`(?is)\bdata-id\s*=\s*"(\d+)"`)
	buzzBaseURLRe = regexp.MustCompile(`(?is)\bbase_url\s*:\s*['"]([^'"]+)['"]`)

	vidmolyFileRe = regexp.MustCompile(`(?i)\bfile\s*:\s*['"]([^'"]+\.m3u8[^'"]*)['"]`)
	vidmolySrcRe  = regexp.MustCompile(`(?i)\bsrc\s*:\s*['"]([^'"]+\.m3u8[^'"]*)['"]`)
	iframeSrcRe   = regexp.MustCompile(`(?is)<iframe\b[^>]*\bsrc\s*=\s*["']([^"']+)["']`)

	// megaplay.buzz ships its source list AES-CBC encrypted; key and IV are
	// zero-padded to 32/16 bytes (see e1-player.min.js sourceEncPadKeyBytes).
	buzzSourceKey = "i?LMTAx0Q6,:}50U"
	buzzSourceIV  = "W0;27ToaUpl_P%'c"
)

type Episode struct {
	Number int    `json:"number"`
	ID     string `json:"id"`
	Title  string `json:"title"`
	URL    string `json:"url"`
}

type Server struct {
	Type string `json:"type"`
	Name string `json:"name"`
	URL  string `json:"url"`
}

type Track struct {
	File    string `json:"file"`
	Label   string `json:"label"`
	Kind    string `json:"kind"`
	Default bool   `json:"default,omitempty"`
}

// Source is the resolution result. Type is "mp4", "hls", or "embed"
// (unresolvable — caller should fall back to iframing Embed).
type Source struct {
	Source  string  `json:"source,omitempty"`
	Type    string  `json:"type"`
	Tracks  []Track `json:"tracks,omitempty"`
	Embed   string  `json:"embed"`
	Referer string  `json:"referer,omitempty"`
	Error   string  `json:"error,omitempty"`
}

func get(ctx context.Context, client *http.Client, rawURL string, headers map[string]string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", UserAgent)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	return client.Do(req)
}

func attr(tag, name string) string {
	re := regexp.MustCompile(`(?i)(?:\s|^)` + regexp.QuoteMeta(name) + `\s*=\s*"([^"]*)"`)
	if m := re.FindStringSubmatch(tag); m != nil {
		return html.UnescapeString(m[1])
	}
	return ""
}

func parseEpisodes(page string) []Episode {
	episodes := make([]Episode, 0)
	for _, m := range epAnchorRe.FindAllStringSubmatch(page, -1) {
		attrs := m[1]
		id := attr(attrs, "data-id")
		if id == "" {
			continue
		}
		num, _ := strconv.Atoi(attr(attrs, "data-number"))
		episodes = append(episodes, Episode{
			Number: num,
			ID:     id,
			Title:  attr(attrs, "title"),
			URL:    attr(attrs, "href"),
		})
	}
	return episodes
}

func decodeHash(hash string) (string, error) {
	b, err := base64.StdEncoding.DecodeString(hash)
	if err != nil {
		b, err = base64.RawStdEncoding.DecodeString(hash)
	}
	if err != nil {
		b, err = base64.RawURLEncoding.DecodeString(hash)
	}
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func parseServers(page string) []Server {
	servers := make([]Server, 0)
	for _, m := range serverRe.FindAllStringSubmatch(page, -1) {
		attrs := m[1]
		hash := attr(attrs, "data-hash")
		if hash == "" {
			continue
		}
		decoded, err := decodeHash(hash)
		if err != nil {
			continue
		}
		u, err := url.Parse(decoded)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			continue
		}
		servers = append(servers, Server{
			Type: attr(attrs, "data-type"),
			Name: attr(attrs, "data-server-name"),
			URL:  decoded,
		})
	}
	return servers
}

func fetchAniwatch(ctx context.Context, path string, out any) error {
	resp, err := get(ctx, apiClient, Base+path, map[string]string{
		"Accept":  "*/*",
		"Referer": Referer,
	})
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("aniwatch %s: HTTP %d", path, resp.StatusCode)
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("aniwatch %s: %w", path, err)
	}
	return nil
}

func FetchEpisodes(ctx context.Context, animeID string) ([]Episode, error) {
	var resp struct {
		Status bool   `json:"status"`
		HTML   string `json:"html"`
	}
	if err := fetchAniwatch(ctx, "episode/list/"+animeID, &resp); err != nil {
		return nil, err
	}
	if !resp.Status {
		return nil, errors.New("aniwatch episode list returned status false")
	}
	return parseEpisodes(resp.HTML), nil
}

func FetchServers(ctx context.Context, episodeID string) ([]Server, error) {
	var resp struct {
		Status bool   `json:"status"`
		HTML   string `json:"html"`
	}
	if err := fetchAniwatch(ctx, "episode/servers?episodeId="+url.QueryEscape(episodeID), &resp); err != nil {
		return nil, err
	}
	if !resp.Status {
		return nil, errors.New("aniwatch servers returned status false")
	}
	return parseServers(resp.HTML), nil
}

// ResolveSource maps an embed URL to a direct source. Signed sources expire
// within ~30 min, so call per playback, never cache.
func ResolveSource(ctx context.Context, rawURL string) Source {
	out := Source{Embed: rawURL, Type: "embed"}
	u, err := url.Parse(rawURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		out.Error = "invalid url"
		return out
	}
	var resolveErr error
	switch strings.ToLower(u.Hostname()) {
	case "megaplay.su", "www.megaplay.su":
		resolveErr = resolveMegaplay(ctx, rawURL, &out)
	case "kisskh.megaplay.su":
		resolveErr = resolveKisskh(ctx, rawURL, &out)
	case "megaplay.buzz", "www.megaplay.buzz":
		resolveErr = resolveMegaplayBuzz(ctx, rawURL, "https://megaplay.buzz/", &out)
	case "vidtube.site", "www.vidtube.site":
		resolveErr = resolveMegaplayBuzz(ctx, rawURL, "https://vidtube.site/", &out)
	case "gogoanime.me.uk", "www.gogoanime.me.uk":
		resolveErr = resolveGogo(ctx, rawURL, &out)
	case "vidmoly.org", "www.vidmoly.org", "vidmoly.to", "www.vidmoly.to":
		resolveErr = resolveVidmoly(ctx, rawURL, &out)
	}
	if resolveErr != nil {
		out.Source, out.Tracks, out.Type = "", nil, "embed"
		out.Error = resolveErr.Error()
	}
	return out
}

// resolveMegaplayBuzz handles the megaplay.buzz DUB/sub servers. The embed
// page exposes a numeric data-id and a base_url; the player then requests
// {base_url}stream/getSources?id={id} as an AJAX call, which returns caption
// tracks plus an AES-CBC encrypted JSON blob holding the HLS master playlist.
func resolveMegaplayBuzz(ctx context.Context, embedURL, referer string, out *Source) error {
	resp, err := get(ctx, apiClient, embedURL, map[string]string{
		"Referer":        Referer,
		"Accept":         "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8",
		"Sec-Fetch-Dest": "iframe",
		"Sec-Fetch-Mode": "navigate",
		"Sec-Fetch-Site": "cross-site",
	})
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return err
	}
	id, baseURL, err := parseMegaplayBuzzPage(body)
	if err != nil {
		return err
	}
	srcURL := baseURL + "stream/getSources?id=" + url.QueryEscape(id) + "&platform=OTHER&st=other"
	srcResp, err := get(ctx, apiClient, srcURL, map[string]string{
		"Accept":           "application/json, text/javascript, */*; q=0.01",
		"Referer":          embedURL,
		"X-Requested-With": "XMLHttpRequest",
	})
	if err != nil {
		return err
	}
	defer srcResp.Body.Close()
	srcBody, err := io.ReadAll(io.LimitReader(srcResp.Body, 4<<20))
	if err != nil {
		return err
	}
	if srcResp.StatusCode != http.StatusOK {
		return fmt.Errorf("megaplay.buzz sources: HTTP %d", srcResp.StatusCode)
	}
	if err := parseMegaplayBuzzSources(srcBody, out); err != nil {
		return err
	}
	out.Referer = referer
	return nil
}

// resolveGogo handles gogoanime.me.uk, which is only an iframe wrapper around
// a megaplay.buzz player URL; unwrap it and resolve the buzz source.
func resolveGogo(ctx context.Context, embedURL string, out *Source) error {
	resp, err := get(ctx, apiClient, embedURL, map[string]string{"Referer": Referer})
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	m := iframeSrcRe.FindSubmatch(body)
	if m == nil {
		return errors.New("gogoanime: iframe not found")
	}
	inner := html.UnescapeString(string(m[1]))
	u, err := url.Parse(inner)
	if err != nil || u.Host == "" {
		return errors.New("gogoanime: invalid iframe url")
	}
	switch strings.ToLower(u.Hostname()) {
	case "megaplay.buzz", "www.megaplay.buzz":
		return resolveMegaplayBuzz(ctx, inner, "https://megaplay.buzz/", out)
	case "vidtube.site", "www.vidtube.site":
		return resolveMegaplayBuzz(ctx, inner, "https://vidtube.site/", out)
	}
	return fmt.Errorf("gogoanime: unsupported iframe host %s", u.Hostname())
}

func parseMegaplayBuzzPage(body []byte) (id, baseURL string, err error) {
	if m := buzzIDRe.FindSubmatch(body); m != nil {
		id = string(m[1])
	}
	if id == "" {
		if m := buzzAnyIDRe.FindSubmatch(body); m != nil {
			id = string(m[1])
		}
	}
	if id == "" {
		return "", "", errors.New("megaplay.buzz: data-id not found")
	}
	baseURL = "https://megaplay.buzz/"
	if m := buzzBaseURLRe.FindSubmatch(body); m != nil && strings.HasPrefix(string(m[1]), "https://") {
		baseURL = string(m[1])
	}
	if !strings.HasSuffix(baseURL, "/") {
		baseURL += "/"
	}
	return id, baseURL, nil
}

func parseMegaplayBuzzSources(body []byte, out *Source) error {
	var payload struct {
		Tracks  []Track         `json:"tracks"`
		Enc     string          `json:"enc"`
		Sources json.RawMessage `json:"sources"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return fmt.Errorf("megaplay.buzz sources: %w", err)
	}
	var file string
	switch {
	case payload.Enc != "":
		plain, err := decryptBuzzSources(payload.Enc)
		if err != nil {
			return err
		}
		var decoded struct {
			File string `json:"file"`
		}
		if err := json.Unmarshal(plain, &decoded); err != nil {
			return fmt.Errorf("megaplay.buzz decrypted source: %w", err)
		}
		file = decoded.File
	case len(payload.Sources) > 0:
		var one struct {
			File string `json:"file"`
		}
		if err := json.Unmarshal(payload.Sources, &one); err == nil && one.File != "" {
			file = one.File
		} else {
			var many []struct {
				File string `json:"file"`
			}
			if err := json.Unmarshal(payload.Sources, &many); err == nil && len(many) > 0 {
				file = many[0].File
			}
		}
	}
	if file == "" {
		return errors.New("megaplay.buzz: no source in response")
	}
	out.Source = file
	out.Type = inferType(file, "hls")
	out.Tracks = payload.Tracks
	return nil
}

func decryptBuzzSources(enc string) ([]byte, error) {
	enc = strings.TrimRight(enc, "=")
	ct, err := base64.RawURLEncoding.DecodeString(enc)
	if err != nil {
		// tolerate standard base64 too
		if ct, err = base64.RawStdEncoding.DecodeString(enc); err != nil {
			return nil, fmt.Errorf("megaplay.buzz: decode enc: %w", err)
		}
	}
	key := make([]byte, 32)
	copy(key, buzzSourceKey)
	iv := make([]byte, 16)
	copy(iv, buzzSourceIV)
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	if len(ct) == 0 || len(ct)%aes.BlockSize != 0 {
		return nil, errors.New("megaplay.buzz: bad ciphertext length")
	}
	plain := make([]byte, len(ct))
	cipher.NewCBCDecrypter(block, iv).CryptBlocks(plain, ct)
	pad := int(plain[len(plain)-1])
	if pad < 1 || pad > aes.BlockSize || pad > len(plain) {
		return nil, errors.New("megaplay.buzz: bad padding")
	}
	return plain[:len(plain)-pad], nil
}

// resolveVidmoly handles vidmoly.org embeds. The embed page is a JW Player
// config with a signed HLS master playlist (multiple quality variants).
func resolveVidmoly(ctx context.Context, embedURL string, out *Source) error {
	resp, err := get(ctx, apiClient, embedURL, map[string]string{
		"Referer": Referer,
		"Accept":  "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8",
	})
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return err
	}
	src, err := parseVidmolyPage(body)
	if err != nil {
		return err
	}
	out.Source = src
	out.Type = inferType(src, "hls")
	out.Referer = "https://vidmoly.org/"
	return nil
}

func parseVidmolyPage(body []byte) (string, error) {
	if m := vidmolyFileRe.FindSubmatch(body); m != nil {
		return html.UnescapeString(string(m[1])), nil
	}
	if m := vidmolySrcRe.FindSubmatch(body); m != nil {
		return html.UnescapeString(string(m[1])), nil
	}
	return "", errors.New("vidmoly: no m3u8 source found")
}

func resolveMegaplay(ctx context.Context, embedURL string, out *Source) error {
	resp, err := get(ctx, apiClient, embedURL, map[string]string{
		"Referer":        Referer,
		"Accept":         "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8",
		"Sec-Fetch-Dest": "iframe",
		"Sec-Fetch-Mode": "navigate",
		"Sec-Fetch-Site": "cross-site",
	})
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return err
	}
	final := resp.Request.URL
	if strings.HasSuffix(strings.ToLower(final.Hostname()), "megavid.buzz") {
		srcURL := *final
		srcURL.Path = strings.TrimRight(srcURL.Path, "/") + "/source"
		srcURL.RawQuery = ""
		return fetchMegavidSource(ctx, srcURL.String(), out)
	}
	if m := megaFileRe.FindSubmatch(body); m != nil {
		src := html.UnescapeString(string(m[1]))
		out.Source = src
		out.Type = inferType(src, "")
		return nil
	}
	return fmt.Errorf("megaplay: no source found (HTTP %d)", resp.StatusCode)
}

func fetchMegavidSource(ctx context.Context, sourceURL string, out *Source) error {
	resp, err := get(ctx, apiClient, sourceURL, map[string]string{
		"Accept":  "application/json",
		"Referer": strings.TrimSuffix(sourceURL, "/source"),
	})
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("megavid source: HTTP %d", resp.StatusCode)
	}
	return parseMegavidSource(body, out)
}

func parseMegavidSource(body []byte, out *Source) error {
	var data struct {
		Status string  `json:"status"`
		Source string  `json:"source"`
		Type   string  `json:"type"`
		Tracks []Track `json:"tracks"`
	}
	if err := json.Unmarshal(body, &data); err != nil {
		return fmt.Errorf("megavid source: %w", err)
	}
	if data.Status != "ok" || data.Source == "" {
		return errors.New("megavid source: empty source")
	}
	out.Source = data.Source
	out.Type = inferType(data.Source, data.Type)
	out.Tracks = data.Tracks
	return nil
}

func resolveKisskh(ctx context.Context, embedURL string, out *Source) error {
	resp, err := get(ctx, apiClient, embedURL, map[string]string{"Referer": Referer})
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return err
	}
	src, tracks, err := parseKisskhPayload(body)
	if err != nil {
		return err
	}
	out.Source = src
	out.Tracks = tracks
	out.Type = inferType(src, "hls")
	return nil
}

func parseKisskhPayload(body []byte) (string, []Track, error) {
	m := payloadRe.FindSubmatch(body)
	if m == nil {
		return "", nil, errors.New("kisskh: player-payload not found")
	}
	var payload struct {
		Source string  `json:"source"`
		Tracks []Track `json:"tracks"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(html.UnescapeString(string(m[1])))), &payload); err != nil {
		return "", nil, fmt.Errorf("kisskh: %w", err)
	}
	if payload.Source == "" {
		return "", nil, errors.New("kisskh: empty source")
	}
	return payload.Source, payload.Tracks, nil
}

func inferType(src, hint string) string {
	h := strings.ToLower(hint)
	if h == "hls" || h == "mp4" {
		return h
	}
	if strings.Contains(h, "mpegurl") || strings.Contains(strings.ToLower(src), ".m3u8") {
		return "hls"
	}
	return "mp4"
}
