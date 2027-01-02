package hls

import (
	"net/url"
	"strings"
	"testing"
)

func mustURL(t *testing.T, s string) *url.URL {
	t.Helper()
	u, err := url.Parse(s)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func TestRewriteSegmentsAndAttrs(t *testing.T) {
	base := mustURL(t, "https://kisskh.megaplay.su/vid/KEY1/KEY2/index.m3u8")
	in := "#EXTM3U\r\n#EXT-X-KEY:METHOD=AES-128,URI=\"key.key\"\r\n#EXTINF:10.4,\r\nsegment_00001.ts\r\n#EXTINF:10.0,\r\nhttps://other.host/v/a.ts\r\n"
	out := string(Rewrite([]byte(in), base, Headers{}))
	if !strings.Contains(out, `URI="/api/hls?url=`+url.QueryEscape("https://kisskh.megaplay.su/vid/KEY1/KEY2/key.key")+`"`) {
		t.Errorf("key URI not rewritten:\n%s", out)
	}
	if !strings.Contains(out, "/api/hls?url="+url.QueryEscape("https://kisskh.megaplay.su/vid/KEY1/KEY2/segment_00001.ts")) {
		t.Errorf("relative segment not rewritten:\n%s", out)
	}
	if !strings.Contains(out, "/api/hls?url="+url.QueryEscape("https://other.host/v/a.ts")) {
		t.Errorf("absolute segment not rewritten:\n%s", out)
	}
	if strings.Contains(out, "\r") {
		t.Errorf("CRLF not normalized")
	}
	if !strings.HasPrefix(strings.TrimSpace(out), "#EXTM3U") {
		t.Errorf("header lost:\n%s", out)
	}
}

func TestRewriteMasterPlaylist(t *testing.T) {
	base := mustURL(t, "https://megaplay.su/uploads/hls/SID/index.m3u8?v=1")
	in := "#EXTM3U\n#EXT-X-STREAM-INF:BANDWIDTH=800000\n720p/index.m3u8\n"
	out := string(Rewrite([]byte(in), base, Headers{}))
	if !strings.Contains(out, "/api/hls?url="+url.QueryEscape("https://megaplay.su/uploads/hls/SID/720p/index.m3u8")) {
		t.Errorf("variant not rewritten:\n%s", out)
	}
}

func TestRewriteKeepsCommentLines(t *testing.T) {
	base := mustURL(t, "https://x.example/a/b.m3u8")
	out := string(Rewrite([]byte("#EXTM3U\n#EXT-X-VERSION:3\n"), base, Headers{}))
	if !strings.Contains(out, "#EXT-X-VERSION:3") {
		t.Errorf("plain comment modified:\n%s", out)
	}
}

func TestRewriteURIAttributeQuoteStyles(t *testing.T) {
	base := mustURL(t, "https://cdn.example/hls/index.m3u8")
	in := "#EXTM3U\n" +
		"#EXT-X-KEY:METHOD=AES-128,URI='single.key'\n" +
		"#EXT-X-MEDIA:TYPE=AUDIO,GROUP-ID=\"a\",NAME=\"en\",URI=unquoted.m3u8\n"
	out := string(Rewrite([]byte(in), base, Headers{}))
	for _, want := range []string{
		`URI="/api/hls?url=` + url.QueryEscape("https://cdn.example/hls/single.key") + `"`,
		`URI="/api/hls?url=` + url.QueryEscape("https://cdn.example/hls/unquoted.m3u8") + `"`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing rewritten URI %q in:\n%s", want, out)
		}
	}
}

func TestRewriteLeavesNonHTTPURIs(t *testing.T) {
	base := mustURL(t, "https://cdn.example/hls/index.m3u8")
	in := "#EXTM3U\n#EXT-X-KEY:METHOD=AES-128,URI=\"data:text/plain;base64,AAAA\"\n#EXTINF:4,\nseg.ts\n"
	out := string(Rewrite([]byte(in), base, Headers{}))
	if !strings.Contains(out, `URI="data:text/plain;base64,AAAA"`) {
		t.Errorf("data URI rewritten:\n%s", out)
	}
	if !strings.Contains(out, "/api/hls?url="+url.QueryEscape("https://cdn.example/hls/seg.ts")) {
		t.Errorf("segment not rewritten:\n%s", out)
	}
}

func TestRewriteCarriesHeaders(t *testing.T) {
	base := mustURL(t, "https://cdn.example/hls/master.m3u8")
	h := Headers{Referer: "https://megaplay.buzz/", Origin: "https://ultracloud.cc"}
	out := string(Rewrite([]byte("#EXTM3U\n#EXT-X-STREAM-INF:BANDWIDTH=1\n720p/index.m3u8\n"), base, h))
	want := "/api/hls?url=" + url.QueryEscape("https://cdn.example/hls/720p/index.m3u8") +
		"&ref=" + url.QueryEscape(h.Referer) + "&org=" + url.QueryEscape(h.Origin)
	if !strings.Contains(out, want) {
		t.Errorf("headers not propagated, want %q in:\n%s", want, out)
	}
}

func TestProxyURLCarriesQueryParams(t *testing.T) {
	base := mustURL(t, "https://ncdn.imgnex.top/anime/ID/master.m3u8?token=T")
	h := Headers{Query: url.Values{"skip": {"8sG45"}}}
	out := ProxyURL(base, "seg.jpg", h)
	want := "/api/hls?url=" + url.QueryEscape("https://ncdn.imgnex.top/anime/ID/seg.jpg") +
		"&q=" + url.QueryEscape("skip=8sG45")
	if out != want {
		t.Errorf("got  %q\nwant %q", out, want)
	}
	q := ParseQueryParams("skip=8sG45")
	if q.Get("skip") != "8sG45" {
		t.Errorf("ParseQueryParams = %v", q)
	}
	if ParseQueryParams("") != nil || ParseQueryParams("%zz") != nil {
		t.Error("ParseQueryParams should return nil for empty or invalid input")
	}
}
