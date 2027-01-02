package aniwatch

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"aniwatchproxy/internal/cache"
)

func TestParseSuggestions(t *testing.T) {
	page := `<div class="result">
  <a href="https://aniwatchtv.ro/anime/naruto-bjfend/" class="nav-item">
    <div class="film-poster"><img data-src="x" alt="Naruto"></div>
    <div class="srp-detail"><h3 class="film-name dynamic-name" data-jname="NARUTO">Naruto</h3></div>
  </a>
  <a href="https://aniwatchtv.ro/anime/boruto-naruto-next-generations/" class="nav-item">
    <div class="srp-detail"><h3 class="film-name">Boruto: Naruto Next Generations</h3></div>
  </a>
  <a href="https://aniwatchtv.ro/other/" class="nav-item"><h3>Ignored</h3></a>
</div>`
	got := parseSuggestions(page)
	if len(got) != 3 {
		t.Fatalf("want 3 results, got %d: %+v", len(got), got)
	}
	if got[0].Title != "Naruto" || got[0].Slug != "naruto-bjfend" || got[0].URL != "https://aniwatchtv.ro/anime/naruto-bjfend/" {
		t.Errorf("got[0] = %+v", got[0])
	}
	if got[1].Title != "Boruto: Naruto Next Generations" || got[1].Slug != "boruto-naruto-next-generations" {
		t.Errorf("got[1] = %+v", got[1])
	}
	if got[2].Slug != "" {
		t.Errorf("got[2] slug should be empty: %+v", got[2])
	}
}

func TestAnimeSlugFromEpisodeURL(t *testing.T) {
	cases := map[string]string{
		"https://aniwatchtv.ro/naruto-ova9-sunny-side-battle-episode-1/": "naruto-ova9-sunny-side-battle",
		"https://aniwatchtv.ro/b-king-episode-18/":                       "b-king",
		"https://aniwatchtv.ro/anime/naruto/":                            "",
		"https://aniwatchtv.ro/random-page/":                             "",
	}
	for in, want := range cases {
		if got := animeSlugFromEpisodeURL(in); got != want {
			t.Errorf("animeSlugFromEpisodeURL(%q) = %q, want %q", in, got, want)
		}
	}
}

const animePageFixture = `<html><body>
<div id="ani_detail">
  <div class="anisc-poster"><div class="film-poster">
    <img src="https://img.example/poster.jpg?fit=300,400&#038;ssl=1" class="film-poster-img" alt="Poster">
  </div></div>
  <div class="anisc-info-wrap"><div class="anisc-info">
    <div class="item"><span class="item-head">Aired:</span> <span class="name">
Oct 20, 1999 to ?
    </span></div>
    <div class="item"><span class="item-head">Status:</span> <span class="name">Finished Airing</span></div>
    <div class="item"><span class="item-head">Overview:</span><div class="text"><p>Some plot.</p></div></div>
    <div class="item item-list"><span class="item-head">Genres:</span> <a href="#">Action</a> <a href="#">Fantasy</a></div>
  </div></div>
  <a data-animeid="47902" data-page="detail">x</a>
  <h2 class="film-name dynamic-name">Naruto OVA9: Sunny Side Battle</h2>
</div></body></html>`

func TestParseAnimeMeta(t *testing.T) {
	m := parseAnimeMeta([]byte(animePageFixture))
	if m.ID != "47902" {
		t.Errorf("ID = %q, want 47902", m.ID)
	}
	if m.Title != "Naruto OVA9: Sunny Side Battle" {
		t.Errorf("Title = %q", m.Title)
	}
	if m.Image != "https://img.example/poster.jpg?fit=300,400&ssl=1" {
		t.Errorf("Image = %q", m.Image)
	}
	if m.Status != "Finished Airing" {
		t.Errorf("Status = %q", m.Status)
	}
	if m.Year != 1999 {
		t.Errorf("Year = %d, want 1999", m.Year)
	}
	if m.Description != "Some plot." {
		t.Errorf("Description = %q", m.Description)
	}
	if len(m.Genres) != 2 || m.Genres[0] != "Action" || m.Genres[1] != "Fantasy" {
		t.Errorf("Genres = %v", m.Genres)
	}
}

func TestFetchAnimeMeta(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, animePageFixture)
	}))
	defer srv.Close()
	m, err := fetchAnimeMeta(context.Background(), srv.URL+"/anime/test/")
	if err != nil {
		t.Fatal(err)
	}
	if m.ID != "47902" || m.Title == "" {
		t.Errorf("meta = %+v", m)
	}
	if _, err := fetchAnimeMeta(context.Background(), "javascript:alert(1)"); err == nil {
		t.Error("want error for invalid url")
	}
}

func TestFetchEpisodeAnimeID(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `<div id="ani_detail" data-anime-id="48163" data-id="48182"></div>`)
	}))
	defer srv.Close()
	if got := fetchEpisodeAnimeID(context.Background(), srv.URL+"/episode-1/"); got != "48163" {
		t.Errorf("fetchEpisodeAnimeID = %q, want 48163", got)
	}
}

func TestFetchAnimeMetaCached(t *testing.T) {
	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		_, _ = io.WriteString(w, animePageFixture)
	}))
	defer srv.Close()
	u := srv.URL + "/anime/cached-test/"
	for i := 0; i < 2; i++ {
		m, err := fetchAnimeMeta(context.Background(), u)
		if err != nil || m.ID != "47902" {
			t.Fatalf("call %d: m=%+v err=%v", i, m, err)
		}
	}
	if n := atomic.LoadInt32(&hits); n != 1 {
		t.Errorf("upstream hits = %d, want 1 (cached)", n)
	}
}

const homeStdCardFixture = `<h2 class="cat-heading">Latest Episode</h2>
<div class="flw-item "> <div class="film-poster">
  <div class="tick ltr">
    <div class="tick-item tick-sub"><i class="fas fa-closed-captioning mr-1"></i>28</div>
    <div class="tick-item tick-eps">52</div>
  </div>
  <img data-src="https://img.example/beyond.jpg" class="film-poster-img" alt="Beyond">
  <a href="https://aniwatchtv.ro/beyond-times-gaze-2nd-season-episode-28/"
     class="film-poster-ahref item-qtip"
     title="Beyond Time&#8217;s Gaze 2nd Season"
     data-id="41783">
    <i class="fas fa-play"></i>
  </a>
</div>
<div class="film-detail">
  <h3 class="film-name">
    <a href="https://aniwatchtv.ro/beyond-times-gaze-2nd-season-episode-28/" title="Beyond Time&#8217;s Gaze 2nd Season" class="dynamic-name">Beyond Time&#8217;s Gaze 2nd Season</a>
  </h3>
  <div class="fd-infor">
    <span class="fdi-item">TV</span>
    <span class="dot"></span>
    <span class="fdi-item fdi-duration">24m min</span>
  </div>
</div>
<div class="clearfix"></div>
</div>
<div class="flw-item "> <div class="film-poster">
  <div class="tick ltr">
    <div class="tick-item tick-sub"><i class="fas fa-closed-captioning mr-1"></i>382</div>
    <div class="tick-item tick-dub"><i class="fas fa-microphone mr-1"></i>39</div>
  </div>
  <img data-src="https://img.example/chiikawa.jpg" class="film-poster-img" alt="Chiikawa">
  <a href="https://aniwatchtv.ro/chiikawa-episode-382/"
     class="film-poster-ahref item-qtip"
     title="Chiikawa"
     data-id="36941">
    <i class="fas fa-play"></i>
  </a>
</div>
<div class="film-detail">
  <h3 class="film-name">
    <a href="https://aniwatchtv.ro/chiikawa-episode-382/" title="Chiikawa" class="dynamic-name">Chiikawa</a>
  </h3>
  <div class="fd-infor">
    <span class="fdi-item">TV</span>
    <span class="dot"></span>
    <span class="fdi-item fdi-duration">5m min</span>
  </div>
</div>
<div class="clearfix"></div>
</div>`

func TestParseHomeSectionsStandardCards(t *testing.T) {
	sections := parseHomeSections([]byte(homeStdCardFixture))
	cards := sections["latest episode"]
	if len(cards) != 2 {
		t.Fatalf("want 2 cards, got %d: %+v", len(cards), cards)
	}
	c := cards[0]
	if c.ID != "41783" || c.Slug != "beyond-times-gaze-2nd-season" || c.Title != "Beyond Time\u2019s Gaze 2nd Season" ||
		c.Image != "https://img.example/beyond.jpg" || c.Format != "TV" || c.Episodes != 52 ||
		c.Href != "https://aniwatchtv.ro/beyond-times-gaze-2nd-season-episode-28/" {
		t.Errorf("card[0] = %+v", c)
	}
	c = cards[1]
	if c.ID != "36941" || c.Slug != "chiikawa" || c.Format != "TV" || c.Episodes != 382 {
		t.Errorf("card[1] = %+v (episodes should fall back to tick-sub)", c)
	}
}

const homeTrendingFixture = `<h2 class="cat-heading">Trending</h2>
<div class="swiper-slide">
  <div class="item">
    <div class="number"><span>01</span><div class="film-title dynamic-name" data-jname="One Piece">One Piece</div></div>
    <a href="https://aniwatchtv.ro/anime/one-piece/" class="film-poster">
      <img data-src="https://img.example/op.jpg" class="film-poster-img" alt="One Piece">
    </a>
    <div class="clearfix"></div>
  </div>
</div>
<div class="swiper-slide">
  <div class="item">
    <div class="number"><span>02</span><div class="film-title dynamic-name" data-jname="Unknown Show">Unknown Show</div></div>
    <a href="https://aniwatchtv.ro/anime/unknown-show/" class="film-poster">
      <img data-src="https://img.example/unknown.jpg" class="film-poster-img" alt="Unknown Show">
    </a>
    <div class="clearfix"></div>
  </div>
</div>
<div class="anif-block">
  <div class="anif-block-header">Top Airing</div>
  <div class="anif-block-ul">
    <ul>
      <li>
        <div class="film-poster item-qtip" data-id="37608">
          <a href="https://aniwatchtv.ro/anime/one-piece/">
            <img data-src="https://img.example/op.jpg" class="film-poster-img">
          </a>
        </div>
      </li>
    </ul>
  </div>
</div>`

func TestParseHomeSectionsTrendingResolvesIDFromPageMap(t *testing.T) {
	sections := parseHomeSections([]byte(homeTrendingFixture))
	cards := sections["trending"]
	if len(cards) != 2 {
		t.Fatalf("want 2 cards, got %d: %+v", len(cards), cards)
	}
	if cards[0].Slug != "one-piece" || cards[0].ID != "37608" || cards[0].Title != "One Piece" || cards[0].Image != "https://img.example/op.jpg" {
		t.Errorf("card[0] = %+v", cards[0])
	}
	if cards[1].Slug != "unknown-show" || cards[1].ID != "" {
		t.Errorf("card[1] = %+v", cards[1])
	}
}

func TestEnrichHomeCardsFetchesFullMeta(t *testing.T) {
	const metaID = "55001"
	page := `<html><body><div id="ani_detail">
  <div class="anisc-poster"><div class="film-poster"><img src="https://img.example/p.jpg" class="film-poster-img"></div></div>
  <div class="anisc-info-wrap"><div class="anisc-info">
    <div class="item"><span class="item-head">Aired:</span> <span class="name">Apr 1, 2024 to ?</span></div>
    <div class="item"><span class="item-head">Status:</span> <span class="name">Currently Airing</span></div>
    <div class="item"><span class="item-head">Overview:</span><div class="text"><p>Full plot.</p></div></div>
    <div class="item item-list"><span class="item-head">Genres:</span> <a href="#">Action</a> <a href="#">Drama</a></div>
  </div></div>
  <a data-animeid="` + metaID + `">x</a>
  <h2 class="film-name dynamic-name">Full Meta Show</h2>
</div></body></html>`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/wp-json/v1/otakuthemes/episode/list/") {
			_, _ = io.WriteString(w, `{"status":true,"totalItems":12}`)
			return
		}
		_, _ = io.WriteString(w, page)
	}))
	defer srv.Close()
	oldBase, oldSite := Base, siteBase
	Base, siteBase = srv.URL+"/wp-json/v1/otakuthemes/", srv.URL
	defer func() { Base, siteBase = oldBase, oldSite }()

	cards := []homeCard{
		{ID: metaID, Slug: "full-meta-show", Title: "Full Meta Show", Image: "img", Format: "TV", Episodes: 52},
		{ID: metaID, Slug: "full-meta-show-2", Title: "Full Meta Show 2", Image: "img", Format: "TV"},
	}
	got := (&Provider{}).enrichHomeCards(context.Background(), cards)
	if len(got) != 2 {
		t.Fatalf("want 2 results, got %d: %+v", len(got), got)
	}
	for i, r := range got {
		if r.Status != "Currently Airing" || r.Description != "Full plot." || r.Year != 2024 ||
			len(r.Genres) != 2 || r.Genres[0] != "Action" || r.Title != "Full Meta Show" {
			t.Errorf("result[%d] missing meta: %+v", i, r)
		}
	}
	if got[0].Episodes != 52 {
		t.Errorf("inline episode count should be kept, got %d", got[0].Episodes)
	}
	if got[1].Episodes != 12 {
		t.Errorf("missing episode count should come from episode list, got %d", got[1].Episodes)
	}
}

func TestEnrichHomeCardsKeepsInlineWhenMetaFails(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	cards := []homeCard{
		{ID: "41783", Slug: "beyond-times-gaze-2nd-season", Title: "Beyond", Image: "img", Format: "TV", Episodes: 52},
		{Slug: "no-id", Title: "No ID", Image: "img"},
	}
	got := (&Provider{}).enrichHomeCards(ctx, cards)
	if len(got) != 1 {
		t.Fatalf("want 1 result (inline id+episodes survive meta failure), got %d: %+v", len(got), got)
	}
	r := got[0]
	if r.ID != "41783" || r.Title != "Beyond" || r.Slug != "beyond-times-gaze-2nd-season" ||
		r.Image != "img" || r.Format != "TV" || r.Episodes != 52 ||
		r.URL != siteBase+"/anime/beyond-times-gaze-2nd-season/" {
		t.Errorf("result = %+v", r)
	}
}

func TestEnrichHomeCardsResolvesCanonicalAnimeFromEpisodePage(t *testing.T) {
	const metaID = "55002"
	realPage := `<html><body><div id="ani_detail">
  <div class="anisc-poster"><div class="film-poster"><img src="https://img.example/p.jpg" class="film-poster-img"></div></div>
  <div class="anisc-info-wrap"><div class="anisc-info">
    <div class="item"><span class="item-head">Aired:</span> <span class="name">Jan 5, 2025 to ?</span></div>
    <div class="item"><span class="item-head">Status:</span> <span class="name">Currently Airing</span></div>
    <div class="item"><span class="item-head">Overview:</span><div class="text"><p>Resolved plot.</p></div></div>
    <div class="item item-list"><span class="item-head">Genres:</span> <a href="#">Action</a></div>
  </div></div>
  <a data-animeid="` + metaID + `">x</a>
  <h2 class="film-name dynamic-name">Canonical Show</h2>
</div></body></html>`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/anime/real-slug/":
			_, _ = io.WriteString(w, realPage)
		case "/wrong-slug-episode-3/":
			_, _ = io.WriteString(w, `<html><body><div class="anisc-detail">
  <h2 class="film-name"> <a href="http://`+r.Host+`/anime/real-slug/" class="text-white dynamic-name" title="Canonical Show">Canonical Show</a></h2>
</div></body></html>`)
		case "/anime/wrong-slug/":
			http.Redirect(w, r, "/", http.StatusMovedPermanently)
		default:
			_, _ = io.WriteString(w, `<html><body>home</body></html>`)
		}
	}))
	defer srv.Close()
	oldBase, oldSite := Base, siteBase
	Base, siteBase = srv.URL+"/wp-json/v1/otakuthemes/", srv.URL
	defer func() { Base, siteBase = oldBase, oldSite }()

	realURL := srv.URL + "/anime/real-slug/"
	cards := []homeCard{{
		ID: metaID, Slug: "wrong-slug", Title: "Canonical Show", Href: srv.URL + "/wrong-slug-episode-3/",
		Format: "TV", Episodes: 24,
	}}
	got := (&Provider{}).enrichHomeCards(context.Background(), cards)
	if len(got) != 1 {
		t.Fatalf("want 1 result, got %d: %+v", len(got), got)
	}
	r := got[0]
	if r.Status != "Currently Airing" || r.Description != "Resolved plot." || r.Year != 2025 ||
		len(r.Genres) != 1 || r.Genres[0] != "Action" {
		t.Errorf("result missing meta: %+v", r)
	}
	if r.Slug != "real-slug" || r.URL != realURL {
		t.Errorf("canonical page not applied: slug=%q url=%q (want %q)", r.Slug, r.URL, realURL)
	}
}

func TestEpisodeTotalCachedAndCoalesced(t *testing.T) {
	// Reset the package-global cache so repeated runs (-count=N) start clean.
	oldCache := epCountCache
	epCountCache = cache.New[int](2000, 10*time.Minute)
	defer func() { epCountCache = oldCache }()

	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		time.Sleep(10 * time.Millisecond)
		_, _ = io.WriteString(w, `{"status":true,"totalItems":12}`)
	}))
	defer srv.Close()
	oldBase := Base
	Base = srv.URL + "/"
	defer func() { Base = oldBase }()

	const id = "ep-test-1"
	results := make(chan int, 4)
	errs := make(chan error, 4)
	for i := 0; i < 4; i++ {
		go func() {
			n, err := episodeTotal(context.Background(), id)
			results <- n
			errs <- err
		}()
	}
	for i := 0; i < 4; i++ {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
		if n := <-results; n != 12 {
			t.Errorf("episodeTotal = %d, want 12", n)
		}
	}
	if n, err := episodeTotal(context.Background(), id); err != nil || n != 12 {
		t.Errorf("cached episodeTotal = %d, %v", n, err)
	}
	if n := atomic.LoadInt32(&hits); n != 1 {
		t.Errorf("upstream hits = %d, want 1 (coalesced+cached)", n)
	}
}
