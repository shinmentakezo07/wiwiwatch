package aniwatch

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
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
