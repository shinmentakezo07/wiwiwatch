// Package hls rewrites HLS playlists so every segment, key and variant URI
// is routed back through the proxy endpoint.
package hls

import (
	"net/url"
	"regexp"
	"strings"
)

var uriAttrRe = regexp.MustCompile(`URI="([^"]+)"`)

// Headers are the upstream request headers a provider's CDN requires.
type Headers struct {
	Referer string
	Origin  string
}

// Rewrite resolves every non-comment URI line and every URI="..." attribute
// against base and replaces it with the proxy path returned by ProxyURL.
// Headers, when non-zero, are carried through to every rewritten URL so the
// CDN keeps seeing the Referer/Origin its provider expects.
func Rewrite(playlist []byte, base *url.URL, h Headers) []byte {
	text := strings.ReplaceAll(string(playlist), "\r\n", "\n")
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		trim := strings.TrimSpace(line)
		if trim == "" {
			continue
		}
		if strings.HasPrefix(trim, "#") {
			lines[i] = uriAttrRe.ReplaceAllStringFunc(line, func(s string) string {
				m := uriAttrRe.FindStringSubmatch(s)
				return `URI="` + ProxyURL(base, m[1], h) + `"`
			})
			continue
		}
		lines[i] = ProxyURL(base, trim, h)
	}
	return []byte(strings.Join(lines, "\n"))
}

// ProxyURL resolves ref against base and returns the /api/hls proxy path.
// Non-HTTP references (data:, skd:, …) are left untouched.
func ProxyURL(base *url.URL, ref string, h Headers) string {
	u, err := base.Parse(ref)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return ref
	}
	out := "/api/hls?url=" + url.QueryEscape(u.String())
	if h.Referer != "" {
		out += "&ref=" + url.QueryEscape(h.Referer)
	}
	if h.Origin != "" {
		out += "&org=" + url.QueryEscape(h.Origin)
	}
	return out
}
