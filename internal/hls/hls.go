// Package hls rewrites HLS playlists so every segment, key and variant URI
// is routed back through the proxy endpoint.
package hls

import (
	"net/url"
	"regexp"
	"sort"
	"strings"
)

var uriAttrRe = regexp.MustCompile(`URI=(?:"([^"]+)"|'([^']+)'|([^,\s]+))`)

// Headers are the upstream request headers a provider's CDN requires.
// Query holds extra query parameters the provider's CDN expects on every
// media request (miruro's "bee" provider sends a skip token this way); they
// are forwarded upstream and embedded in every rewritten URL.
type Headers struct {
	Referer string
	Origin  string
	Query   url.Values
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
				ref := ""
				for _, g := range m[1:] {
					if g != "" {
						ref = g
						break
					}
				}
				if ref == "" {
					return s
				}
				return `URI="` + ProxyURL(base, ref, h) + `"`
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
	if len(h.Query) > 0 {
		// The proxy handler re-applies these params to whatever URL it
		// fetches (master, variant, key, segment), so they survive the
		// relative-resolution that drops the master URL's query string.
		out += "&q=" + url.QueryEscape(encodeQueryParams(h.Query))
	}
	return out
}

// encodeQueryParams serializes extra query params deterministically (sorted
// keys) so rewritten URLs are stable byte-for-byte.
func encodeQueryParams(q url.Values) string {
	if len(q) == 0 {
		return ""
	}
	keys := make([]string, 0, len(q))
	for k := range q {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, k := range keys {
		for _, v := range q[k] {
			if b.Len() > 0 {
				b.WriteByte('&')
			}
			b.WriteString(url.QueryEscape(k))
			b.WriteByte('=')
			b.WriteString(url.QueryEscape(v))
		}
	}
	return b.String()
}

// ParseQueryParams reverses encodeQueryParams.
func ParseQueryParams(s string) url.Values {
	if s == "" {
		return nil
	}
	q, err := url.ParseQuery(s)
	if err != nil || len(q) == 0 {
		return nil
	}
	return q
}
