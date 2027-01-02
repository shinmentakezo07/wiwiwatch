package jikan

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func newTestProvider(srv *httptest.Server) *Provider {
	return &Provider{C: &Client{Base: srv.URL, HTTP: srv.Client()}}
}

func catalogBody() string {
	return `{"pagination":{"has_next_page":true},"data":[
		{"mal_id":1,"title":"Cowboy Bebop","title_english":"Cowboy Bebop",
		 "images":{"jpg":{"large_image_url":"https://img/1.jpg"}},
		 "type":"TV","status":"Finished Airing","episodes":26,"year":1998,
		 "synopsis":"Space bounty hunters.<br />Bounty heads.","genres":[{"name":"Action"},{"name":"Sci-Fi"}]},
		{"mal_id":16498,"title":"Shingeki no Kyojin","title_english":"Attack on Titan",
		 "title_japanese":"進撃の巨人","title_synonyms":["AoT"],
		 "titles":[{"type":"Default","title":"Shingeki no Kyojin"},{"type":"English","title":"Attack on Titan"},{"type":"Synonym","title":"SnK"}],
		 "images":{"jpg":{"large_image_url":"https://img/2.jpg"}},
		 "type":"TV","status":"Currently Airing","episodes":25,"aired":{"prop":{"from":{"year":2013}}},
		 "synopsis":"","genres":[]}]}`
}

func TestCatalogTop(t *testing.T) {

	var path string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.String()
		_, _ = w.Write([]byte(catalogBody()))
	}))
	defer srv.Close()

	p := newTestProvider(srv)
	page, err := p.Catalog(context.Background(), "top", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(path, "/top/anime") || !strings.Contains(path, "page=1") || !strings.Contains(path, "limit=12") {
		t.Errorf("path = %s", path)
	}
	if len(page.Results) != 2 || !page.HasMore {
		t.Fatalf("page = %+v", page)
	}
	r := page.Results[0]
	if r.ID != "1" || r.Title != "Cowboy Bebop" || r.Image != "https://img/1.jpg" {
		t.Errorf("results[0] = %+v", r)
	}
	if r.Format != "TV" || r.Status != "finished" || r.Year != 1998 || r.Episodes != 26 {
		t.Errorf("results[0] metadata = %+v", r)
	}
	if r.Description != "Space bounty hunters.\nBounty heads." {
		t.Errorf("results[0].Description = %q", r.Description)
	}
	if len(r.Genres) != 2 {
		t.Errorf("results[0].Genres = %v", r.Genres)
	}
	// English title preferred; fallback year from aired.prop; empty synopsis stays empty.
	r1 := page.Results[1]
	if r1.Title != "Attack on Titan" || r1.Year != 2013 || r1.Status != "airing" {
		t.Errorf("results[1] = %+v", r1)
	}
	if r1.Description != "" || len(r1.Genres) != 0 {
		t.Errorf("results[1] extras = %q %v", r1.Description, r1.Genres)
	}
	wantAliases := []string{"Shingeki no Kyojin", "進撃の巨人", "AoT", "SnK"}
	if len(r1.Aliases) != len(wantAliases) {
		t.Fatalf("results[1].Aliases = %+v, want %v", r1.Aliases, wantAliases)
	}
	for i, w := range wantAliases {
		if r1.Aliases[i] != w {
			t.Errorf("aliases[%d] = %q, want %q (all: %v)", i, r1.Aliases[i], w, r1.Aliases)
		}
	}
}

func TestCatalogSectionPaths(t *testing.T) {
	cases := []struct {
		section, want string
	}{
		{"trending", "/top/anime?filter=airing"},
		{"popular", "/top/anime?filter=bypopularity"},
		{"latest", "/seasons/now"},
		{"new", "/anime?status=airing&sfw=true&order_by=start_date&sort=desc"},
		{"upcoming", "/seasons/upcoming"},
		{"unknown-section", "/top/anime"},
	}
	for _, c := range cases {
		var path string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			path = r.URL.String()
			_, _ = w.Write([]byte(catalogBody()))
		}))
		p := newTestProvider(srv)
		if _, err := p.Catalog(context.Background(), c.section, nil); err != nil {
			t.Fatalf("section %q: %v", c.section, err)
		}
		if !strings.HasPrefix(path, c.want) {
			t.Errorf("section %q path = %q, want prefix %q", c.section, path, c.want)
		}
		srv.Close()
	}
}

func TestSearchEncodesQuery(t *testing.T) {
	var path string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.String()
		_, _ = w.Write([]byte(catalogBody()))
	}))
	defer srv.Close()

	p := newTestProvider(srv)
	if _, err := p.Search(context.Background(), "naruto shippuden", nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(path, "q=naruto+shippuden") || !strings.Contains(path, "sfw=true") {
		t.Errorf("path = %s", path)
	}
	if _, err := p.Search(context.Background(), "  ", nil); err != nil {
		t.Fatal(err)
	}
}

func TestSearchNumericQueryResolvesByID(t *testing.T) {
	var path string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		_, _ = w.Write([]byte(`{"data":{"mal_id":1,"title":"Cowboy Bebop","title_english":"Cowboy Bebop",
			"images":{"jpg":{"large_image_url":"https://img/1.jpg"}},
			"type":"TV","status":"Finished Airing","episodes":26,"year":1998,
			"synopsis":"","genres":[]}}`))
	}))
	defer srv.Close()

	page, err := newTestProvider(srv).Search(context.Background(), "1", nil)
	if err != nil {
		t.Fatal(err)
	}
	if path != "/anime/1" {
		t.Errorf("path = %s, want /anime/1", path)
	}
	if len(page.Results) != 1 || page.Results[0].ID != "1" || page.Results[0].Title != "Cowboy Bebop" {
		t.Errorf("page = %+v", page)
	}
}

func TestEpisodes(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/anime/1/episodes" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{"data":[
			{"mal_id":1,"title":"Asteroid Blues"},
			{"mal_id":2,"title":""}]}`))
	}))
	defer srv.Close()

	p := newTestProvider(srv)
	eps, err := p.Episodes(context.Background(), "1", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(eps) != 2 {
		t.Fatalf("eps = %+v", eps)
	}
	if eps[0].Number != 1 || eps[0].ID != "1" || eps[0].Title != "Asteroid Blues" {
		t.Errorf("eps[0] = %+v", eps[0])
	}
	if eps[1].Title != "Episode 2" {
		t.Errorf("eps[1] = %+v", eps[1])
	}
	if _, err := p.Episodes(context.Background(), "abc", nil); err == nil {
		t.Error("bad id accepted")
	}
}

func TestEpisodesPaginatesAllPages(t *testing.T) {
	var pages []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/anime/21/episodes" {
			http.NotFound(w, r)
			return
		}
		pages = append(pages, r.URL.RawQuery)
		switch r.URL.Query().Get("page") {
		case "", "1":
			_, _ = w.Write([]byte(`{"pagination":{"last_visible_page":2,"has_next_page":true},"data":[
				{"mal_id":1,"title":"Ep 1"},{"mal_id":2,"title":""}]}`))
		case "2":
			_, _ = w.Write([]byte(`{"pagination":{"last_visible_page":2,"has_next_page":false},"data":[
				{"mal_id":0,"title":"Ep 3"}]}`))
		default:
			http.Error(w, "unexpected page", 400)
		}
	}))
	defer srv.Close()

	eps, err := newTestProvider(srv).Episodes(context.Background(), "21", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(pages) != 2 {
		t.Fatalf("page requests = %v, want 2", pages)
	}
	if len(eps) != 3 || eps[0].Title != "Ep 1" || eps[1].Title != "Episode 2" || eps[2].Title != "Ep 3" || eps[2].Number != 3 {
		t.Errorf("eps = %+v", eps)
	}
}

func TestEpisodesPageCap(t *testing.T) {
	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := atomic.AddInt32(&hits, 1)
		_, _ = fmt.Fprintf(w, `{"pagination":{"last_visible_page":999,"has_next_page":true},"data":[{"mal_id":%d,"title":"Ep"}]}`, n)
	}))
	defer srv.Close()

	eps, err := newTestProvider(srv).Episodes(context.Background(), "999", nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := int(atomic.LoadInt32(&hits)); got != maxEpisodePages {
		t.Errorf("hits = %d, want cap %d", got, maxEpisodePages)
	}
	if len(eps) != maxEpisodePages {
		t.Errorf("eps = %d, want %d", len(eps), maxEpisodePages)
	}
}

func TestServersAndStreamError(t *testing.T) {
	p := newTestProvider(httptest.NewServer(nil))
	if _, err := p.Servers(context.Background(), "1", nil); err == nil {
		t.Error("Servers should error")
	}
	if src := p.Stream(context.Background(), "", nil); src.Type != "error" {
		t.Errorf("Stream = %+v", src)
	}
}
