package aniyan

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

func TestEpisodesSingleAnime(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/data/anime" || r.URL.Query().Get("slug") != "test-anime" {
			t.Errorf("unexpected request: %s", r.URL.String())
		}
		_, _ = io.WriteString(w, `{"anime":{"id":1,"slug":"test-anime","chapters":[
		  {"id":150726,"chapter_number":"1","title":"Episode 1"},
		  {"id":150727,"chapter_number":"2","title":""}]},"related":[],"seasons":[],"slug":"test-anime"}`)
	}))
	defer srv.Close()

	p := &Provider{C: &Client{Base: srv.URL, HTTP: srv.Client(), UserAgent: "test"}}
	eps, err := p.Episodes(context.Background(), "test-anime", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(eps) != 2 {
		t.Fatalf("want 2 episodes, got %d: %+v", len(eps), eps)
	}
	if eps[0].ID != "150726" || eps[0].Number != 1 || eps[0].Title != "Episode 1" {
		t.Errorf("eps[0] = %+v", eps[0])
	}
	if eps[1].ID != "150727" || eps[1].Title != "Episode 2" {
		t.Errorf("eps[1] = %+v", eps[1])
	}
}

func TestEpisodesListPicksMatchingSlug(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"anime":[
		  {"id":1,"slug":"other","chapters":[{"id":1,"chapter_number":"1","title":"Other"}]},
		  {"id":2,"slug":"wanted","chapters":[{"id":9,"chapter_number":"5","title":"Wanted Ep"}]}]}`)
	}))
	defer srv.Close()

	p := &Provider{C: &Client{Base: srv.URL, HTTP: srv.Client(), UserAgent: "test"}}
	eps, err := p.Episodes(context.Background(), "wanted", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(eps) != 1 || eps[0].ID != "9" || eps[0].Number != 5 || eps[0].Title != "Wanted Ep" {
		t.Errorf("eps = %+v", eps)
	}
}

func TestEpisodesNotFound(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"anime":null}`)
	}))
	defer srv.Close()
	p := &Provider{C: &Client{Base: srv.URL, HTTP: srv.Client(), UserAgent: "test"}}
	if _, err := p.Episodes(context.Background(), "missing", nil); err == nil {
		t.Error("want error for null anime")
	}
}

func TestServers(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/data/servers" || r.URL.Query().Get("chapter") != "150726" {
			t.Errorf("unexpected request: %s", r.URL.String())
		}
		_, _ = io.WriteString(w, `{"ok":true,"chapter_id":150726,"servers":{
		  "sub":[{"name":"Vidstream-2","link":"https://megaplay.buzz/stream/s-2/727500/sub"}],
		  "dub":[{"name":"Vidstream-2","link":"https://megaplay.buzz/stream/s-2/727500/dub"}],
		  "hsub":[{"name":"HD-1","link":"https://megaplay.buzz/stream/s-2/727500/sub?v=3"}]}}`)
	}))
	defer srv.Close()

	p := &Provider{C: &Client{Base: srv.URL, HTTP: srv.Client(), UserAgent: "test"}}
	servers, err := p.Servers(context.Background(), "150726", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(servers) != 3 {
		t.Fatalf("want 3 servers, got %d: %+v", len(servers), servers)
	}
	// sorted keys: dub, hsub, sub
	if servers[0].Type != "dub" || servers[0].Track != "dub" || servers[0].URL != "https://megaplay.buzz/stream/s-2/727500/dub" {
		t.Errorf("dub = %+v", servers[0])
	}
	if servers[1].Type != "sub" || servers[1].Track != "hsub" || servers[1].Name != "hsub · HD-1" {
		t.Errorf("hsub = %+v", servers[1])
	}
	if servers[2].Type != "sub" || servers[2].Track != "sub" || servers[2].Name != "Vidstream-2" {
		t.Errorf("sub = %+v", servers[2])
	}
}

func TestSearch(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/data/suggest" || r.URL.Query().Get("q") != "naruto" {
			t.Errorf("unexpected request: %s", r.URL.String())
		}
		_, _ = io.WriteString(w, `{"anime":[
		  {"id":958,"slug":"naruto-eybxz","title":"Naruto","poster":"https://cdn.example/n.jpg","type":"TV","status":"Finished Airing","year":2002,"ep_count":220,"short_description":"A ninja story.","genres":[{"slug":"action","name":"Action"},{"slug":"adventure","name":"Adventure"}]},
		  {"id":1498,"slug":"naruto-shippuden-c8gov","title":"Naruto: Shippuden","type":"TV","year":2007,"ep_count":500}]}`)
	}))
	defer srv.Close()

	p := &Provider{C: &Client{Base: srv.URL, HTTP: srv.Client(), UserAgent: "test"}}
	pg, err := p.Search(context.Background(), "naruto", nil)
	if err != nil {
		t.Fatal(err)
	}
	res := pg.Results
	if len(res) != 2 {
		t.Fatalf("want 2 results, got %d: %+v", len(res), res)
	}
	if res[0].ID != "naruto-eybxz" || res[0].Slug != "naruto-eybxz" || res[0].Title != "Naruto" || res[0].Episodes != 220 || res[0].Year != 2002 || res[0].Image != "https://cdn.example/n.jpg" {
		t.Errorf("res[0] = %+v", res[0])
	}
	if res[0].Description != "A ninja story." || len(res[0].Genres) != 2 || res[0].Genres[0] != "Action" {
		t.Errorf("res[0] desc/genres = %+v", res[0])
	}
	if res[1].ID != "naruto-shippuden-c8gov" || res[1].Title != "Naruto: Shippuden" {
		t.Errorf("res[1] = %+v", res[1])
	}
	// Client-side pagination: per_page=1&page=2 returns the second result.
	pg2, err := p.Search(context.Background(), "naruto", url.Values{"page": {"2"}, "per_page": {"1"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(pg2.Results) != 1 || pg2.Results[0].ID != "naruto-shippuden-c8gov" {
		t.Errorf("page2 = %+v", pg2)
	}
	if pg2.Total != 2 || pg2.Page != 2 || pg2.PerPage != 1 || pg2.HasMore {
		t.Errorf("page2 meta = %+v", pg2)
	}
	// Empty query returns no results without hitting the network.
	if pg, err := p.Search(context.Background(), "  ", nil); err != nil || len(pg.Results) != 0 {
		t.Errorf("empty query: %+v, %v", pg, err)
	}
}

func TestStreamInvalidURL(t *testing.T) {
	p := NewProvider()
	src := p.Stream(context.Background(), "javascript:alert(1)", nil)
	if src.Type != "embed" || src.Error == "" {
		t.Errorf("src = %+v", src)
	}
}
