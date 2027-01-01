package aniwatch

import (
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
)

const serversHTML = `<div class="ps_-block ps_-block-sub servers-sub">
  <div class="ps__-title">SUB:</div>
  <div class="ps__-list">
    <div class="item server-item" data-type="sub" data-server-name="HD-2" data-hash="aHR0cHM6Ly9tZWdhcGxheS5zdS9lbWJlZC5waHA/c2lkPVJYVlhNSGw2TUdWMWRFeGFNR05YVFd0R2FTdHFkejA5">
      <a href="javascript:;" class="btn">HD-2</a>
    </div>
    <div class="item server-item" data-type="sub" data-server-name="HD-1" data-hash="aHR0cHM6Ly9raXNza2gubWVnYXBsYXkuc3Uva2lzc2toLzIyNTgyNg==">
      <a href="javascript:;" class="btn">HD-1</a>
    </div>
  </div>
</div>
<div class="ps_-block ps_-block-sub servers-dub">
  <div class="ps__-title">DUB:</div>
  <div class="ps__-list">
    <div class="item server-item" data-type="dub" data-server-name="HD-1" data-hash="aHR0cHM6Ly9tZWdhcGxheS5idXp6L3N0cmVhbS9zLTIvMTgxNzUxL2R1Yj9zPXRjZG4mYXV0b3N0YXJ0PXRydWU=">
      <a href="javascript:;" class="btn">HD-1</a>
    </div>
  </div>
</div>`

const episodesHTML = `<div class="ss-list">
  <a title="Episode 1" class="ssl-item ep-item" data-number="1" data-id="37611" href="https://aniwatchtv.ro/black-clover-season-2-episode-1/">
    <div class="ssli-order">1</div><div class="ssli-detail"><div class="ep-name dynamic-name" data-jname="Episode 1" title="Episode 1">Episode 1</div></div>
  </a>
  <a title="Episode 2" class="ssl-item ep-item" data-number="2" data-id="39002" href="https://aniwatchtv.ro/black-clover-season-2-episode-2/">
    <div class="ssli-order">2</div>
  </a>
</div>`

func TestParseEpisodes(t *testing.T) {
	eps := parseEpisodes(episodesHTML)
	if len(eps) != 2 {
		t.Fatalf("want 2 episodes, got %d", len(eps))
	}
	want := Episode{Number: 1, ID: "37611", Title: "Episode 1", URL: "https://aniwatchtv.ro/black-clover-season-2-episode-1/"}
	if eps[0] != want {
		t.Fatalf("eps[0] = %+v, want %+v", eps[0], want)
	}
	if eps[1].ID != "39002" || eps[1].Number != 2 {
		t.Fatalf("eps[1] = %+v", eps[1])
	}
}

func TestParseServers(t *testing.T) {
	servers := parseServers(serversHTML)
	if len(servers) != 3 {
		t.Fatalf("want 3 servers, got %d", len(servers))
	}
	sub2, sub1, dub := servers[0], servers[1], servers[2]
	if sub2.Name != "HD-2" || sub2.Type != "sub" || sub2.URL != "https://megaplay.su/embed.php?sid=RXVXMHl6MGV1dExaMGNXTWtGaStqdz09" {
		t.Errorf("sub2 = %+v", sub2)
	}
	if sub1.Name != "HD-1" || sub1.URL != "https://kisskh.megaplay.su/kisskh/225826" {
		t.Errorf("sub1 = %+v", sub1)
	}
	if dub.Type != "dub" || dub.Name != "HD-1" || dub.URL != "https://megaplay.buzz/stream/s-2/181751/dub?s=tcdn&autostart=true" {
		t.Errorf("dub = %+v", dub)
	}
}

func TestDecodeHashRawStdFallback(t *testing.T) {
	// padding stripped: StdEncoding fails, RawStdEncoding should recover it
	got, err := decodeHash("aHR0cHM6Ly9raXNza2gubWVnYXBsYXkuc3Uva2lzc2toLzIyNTgyNg")
	if err != nil || got != "https://kisskh.megaplay.su/kisskh/225826" {
		t.Fatalf("got %q, %v", got, err)
	}
}

func TestParseMegavidSource(t *testing.T) {
	body := []byte(`{"status":"ok","source":"https://cdn.anihoshi.tv/25/1/sub/video.mp4?exp=1798832105&sig=abc","tracks":[{"file":"https://play.anihoshi.tv/m/267/english.vtt?expires=1&signature=x","label":"English","kind":"captions","default":true}],"mega":true,"type":"mp4"}`)
	var out Source
	if err := parseMegavidSource(body, &out); err != nil {
		t.Fatal(err)
	}
	if out.Type != "mp4" || out.Source != "https://cdn.anihoshi.tv/25/1/sub/video.mp4?exp=1798832105&sig=abc" {
		t.Errorf("out = %+v", out)
	}
	if len(out.Tracks) != 1 || out.Tracks[0].Label != "English" || !out.Tracks[0].Default {
		t.Errorf("tracks = %+v", out.Tracks)
	}
}

func TestParseMegavidSourceInvalid(t *testing.T) {
	var out Source
	if err := parseMegavidSource([]byte(`{"status":"error"}`), &out); err == nil {
		t.Fatal("want error for non-ok status")
	}
}

func TestParseKisskhPayload(t *testing.T) {
	body := []byte(`<html><script type="application/json" id="player-payload">{"source":"https://kisskh.megaplay.su/vid/abc/index.m3u8","tracks":[],"autoplay":false}</script></html>`)
	src, tracks, err := parseKisskhPayload(body)
	if err != nil {
		t.Fatal(err)
	}
	if src != "https://kisskh.megaplay.su/vid/abc/index.m3u8" || len(tracks) != 0 {
		t.Errorf("src=%q tracks=%v", src, tracks)
	}
}

func TestInferType(t *testing.T) {
	cases := []struct{ src, hint, want string }{
		{"https://x/a.m3u8", "", "hls"},
		{"https://x/a.mp4", "hls", "hls"},
		{"https://x/a/video.mp4", "", "mp4"},
		{"https://x/a", "application/x-mpegurl", "hls"},
	}
	for _, c := range cases {
		if got := inferType(c.src, c.hint); got != c.want {
			t.Errorf("inferType(%q,%q) = %q, want %q", c.src, c.hint, got, c.want)
		}
	}
}

func TestParseMegaplayBuzzPage(t *testing.T) {
	page := []byte(`<div id="megaplay-player" data-id="180686" data-realid="181751"></div>
<script>window.settings = { base_url: 'https://megaplay.buzz/videojs/', autoplay: true }</script>`)
	id, base, err := parseMegaplayBuzzPage(page)
	if err != nil {
		t.Fatal(err)
	}
	if id != "180686" || base != "https://megaplay.buzz/videojs/" {
		t.Errorf("id=%q base=%q", id, base)
	}
	// Missing base_url falls back to the root player.
	_, base, err = parseMegaplayBuzzPage([]byte(`<div data-id="42"></div>`))
	if err != nil || base != "https://megaplay.buzz/" {
		t.Errorf("fallback base=%q err=%v", base, err)
	}
	if _, _, err := parseMegaplayBuzzPage([]byte(`<div></div>`)); err == nil {
		t.Error("want error when data-id missing")
	}
}

func encryptBuzzForTest(t *testing.T, plain string) string {
	t.Helper()
	key := make([]byte, 32)
	copy(key, buzzSourceKey)
	iv := make([]byte, 16)
	copy(iv, buzzSourceIV)
	block, err := aes.NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	pad := aes.BlockSize - len(plain)%aes.BlockSize
	padded := []byte(plain + strings.Repeat(string(rune(pad)), pad))
	ct := make([]byte, len(padded))
	cipher.NewCBCEncrypter(block, iv).CryptBlocks(ct, padded)
	return base64.RawURLEncoding.EncodeToString(ct)
}

func TestParseMegaplayBuzzSourcesEncrypted(t *testing.T) {
	enc := encryptBuzzForTest(t, `{"file":"https://fetch1.nexabloom.top/anime/x/master.m3u8"}`)
	body, _ := json.Marshal(map[string]any{
		"tracks": []Track{{File: "https://subs.example/english.vtt", Label: "English", Kind: "captions", Default: true}},
		"enc":    enc,
	})
	var out Source
	if err := parseMegaplayBuzzSources(body, &out); err != nil {
		t.Fatal(err)
	}
	if out.Source != "https://fetch1.nexabloom.top/anime/x/master.m3u8" || out.Type != "hls" {
		t.Errorf("out = %+v", out)
	}
	if len(out.Tracks) != 1 || out.Tracks[0].Label != "English" || !out.Tracks[0].Default {
		t.Errorf("tracks = %+v", out.Tracks)
	}
}

func TestParseMegaplayBuzzSourcesPlain(t *testing.T) {
	body := []byte(`{"sources":[{"file":"https://cdn.example/master.m3u8"}],"tracks":[]}`)
	var out Source
	if err := parseMegaplayBuzzSources(body, &out); err != nil {
		t.Fatal(err)
	}
	if out.Source != "https://cdn.example/master.m3u8" || out.Type != "hls" {
		t.Errorf("out = %+v", out)
	}
	if err := parseMegaplayBuzzSources([]byte(`{"error":"Forbidden"}`), &out); err == nil {
		t.Error("want error for error payload")
	}
}

func TestDecryptBuzzSourcesRejectsBadInput(t *testing.T) {
	for _, enc := range []string{"", "not-base64!!", "AAAA"} {
		if _, err := decryptBuzzSources(enc); err == nil {
			t.Errorf("decryptBuzzSources(%q) want error", enc)
		}
	}
}

func TestParseVidmolyPage(t *testing.T) {
	page := []byte(`<script>jwplayer("v").setup({sources: [{ file: 'https://prx-1.vmptp.online/hls2/02/02987/abc_,n,l,.urlset/master.m3u8?t=TOKEN&s=1&e=43200', label: 'Auto' }]})</script>`)
	got, err := parseVidmolyPage(page)
	if err != nil {
		t.Fatal(err)
	}
	if got != "https://prx-1.vmptp.online/hls2/02/02987/abc_,n,l,.urlset/master.m3u8?t=TOKEN&s=1&e=43200" {
		t.Errorf("got %q", got)
	}
	if _, err := parseVidmolyPage([]byte(`<html>Embed Only</html>`)); err == nil {
		t.Error("want error when no m3u8 present")
	}
}

func TestResolveSourceInvalidURL(t *testing.T) {
	out := ResolveSource(t.Context(), "javascript:alert(1)")
	if out.Type != "embed" || out.Error == "" {
		t.Errorf("out = %+v", out)
	}
}
