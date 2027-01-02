package reanime

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

const pageFixture = `{"type":"data","nodes":[
  {"type":"data","data":[{"globalChatOff":1},false,null]},
  null,
  {"type":"data","data":[
    {"anime":1,"episodes":2},
    {"anime_id":3,"anilist_id":4,"mal_id":5},
    [6],
    "black-clover",
    97940,
    34572,
    {"episode_number":7,"title":8,"playable":9},
    1,
    "Asta and Yuno",
    true
  ]}
]}`

func TestParsePage(t *testing.T) {
	page, err := parsePage([]byte(pageFixture))
	if err != nil {
		t.Fatal(err)
	}
	anime, ok := page["anime"].(map[string]any)
	if !ok {
		t.Fatalf("anime = %#v", page["anime"])
	}
	if anime["anime_id"] != "black-clover" || toInt(anime["anilist_id"]) != 97940 || toInt(anime["mal_id"]) != 34572 {
		t.Errorf("anime = %+v", anime)
	}
	eps, ok := page["episodes"].([]any)
	if !ok || len(eps) != 1 {
		t.Fatalf("episodes = %#v", page["episodes"])
	}
	ep := eps[0].(map[string]any)
	if toInt(ep["episode_number"]) != 1 || ep["title"] != "Asta and Yuno" || ep["playable"] != true {
		t.Errorf("episode = %+v", ep)
	}
}

func TestEpisodes(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/watch/black-clover/__data.json" {
			t.Errorf("unexpected path: %s", r.URL.String())
		}
		_, _ = io.WriteString(w, pageFixture)
	}))
	defer srv.Close()

	p := &Provider{C: &Client{Base: srv.URL, HTTP: srv.Client(), UserAgent: "test"}}
	eps, err := p.Episodes(context.Background(), "black-clover", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(eps) != 1 {
		t.Fatalf("want 1 episode, got %d: %+v", len(eps), eps)
	}
	if eps[0].Number != 1 || eps[0].ID != "black-clover:1" || eps[0].Title != "Asta and Yuno" {
		t.Errorf("eps[0] = %+v", eps[0])
	}
}

func TestServers(t *testing.T) {
	var sawFlixQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/watch/black-clover/__data.json":
			_, _ = io.WriteString(w, pageFixture)
		case "/api/flix/97940/1":
			sawFlixQuery = r.URL.RawQuery
			_, _ = io.WriteString(w, `{"success":true,"servers":[
			  {"$id":"hd1-abc-sub","serverName":"HD-1","dataLink":"https://flixcloud.cc/e/abc?v=1","dataType":"sub","softsub":false,"hardsub":false},
			  {"$id":"hd1-abc-dub","serverName":"HD-1","dataLink":"https://flixcloud.cc/e/abc?v=1","dataType":"dub"},
			  {"$id":"hd2-abc-sub","serverName":"HD-2","dataLink":"https://flixcloud.cc/e/abc?v=2","dataType":"s-sub"},
			  {"$id":"bad","serverName":"NoLink","dataLink":"","dataType":"sub"}]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	p := &Provider{C: &Client{Base: srv.URL, HTTP: srv.Client(), UserAgent: "test"}}
	servers, err := p.Servers(context.Background(), "black-clover:1", nil)
	if err != nil {
		t.Fatal(err)
	}
	if sawFlixQuery != "mal=34572" {
		t.Errorf("flix query = %q, want mal=34572", sawFlixQuery)
	}
	if len(servers) != 3 {
		t.Fatalf("want 3 servers, got %d: %+v", len(servers), servers)
	}
	if servers[0].Type != "sub" || servers[0].Track != "sub" || servers[0].Name != "HD-1" || servers[0].URL != "https://flixcloud.cc/e/abc?v=1" {
		t.Errorf("servers[0] = %+v", servers[0])
	}
	if servers[1].Type != "dub" || servers[1].Track != "dub" {
		t.Errorf("servers[1] = %+v", servers[1])
	}
	if servers[2].Type != "sub" || servers[2].Track != "s-sub" || servers[2].URL != "https://flixcloud.cc/e/abc?v=2" {
		t.Errorf("servers[2] = %+v", servers[2])
	}
	if _, err := p.Servers(context.Background(), "no-colon", nil); err == nil {
		t.Error("want error for malformed episode id")
	}
}

const searchFixture = `{"type":"data","nodes":[
  {"type":"data","data":[{"globalChatOff":1},false,null]},
  {"type":"data","data":[
    {"initial":1},
    {"results":2,"total":3},
    [4],
    1,
    {"anime_id":5,"anilist_id":6,"title":7,"cover_image":9,"format":11,"season_year":12,"episodes":13},
    "naruto-bjfend",
    20,
    {"english":8},
    "Naruto",
    {"large":10},
    "https://img.example/n.jpg",
    "TV",
    2002,
    220
  ]}
]}`

func TestTitlesFrom(t *testing.T) {
	got := titlesFrom(map[string]any{
		"english":        "Attack on Titan",
		"romaji":         "Shingeki no Kyojin",
		"native":         "進撃の巨人",
		"user_preferred": "Shingeki no Kyojin",
	})
	want := []string{"Attack on Titan", "Shingeki no Kyojin", "進撃の巨人"}
	if len(got) != len(want) {
		t.Fatalf("titlesFrom = %+v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("titlesFrom[%d] = %q, want %q", i, got[i], want[i])
		}
	}
	if s := titlesFrom("Naruto"); len(s) != 1 || s[0] != "Naruto" {
		t.Errorf("titlesFrom(string) = %+v", s)
	}
}

func TestSearch(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/search/__data.json" || r.URL.Query().Get("q") != "naruto" {
			t.Errorf("unexpected request: %s", r.URL.String())
		}
		_, _ = io.WriteString(w, searchFixture)
	}))
	defer srv.Close()

	p := &Provider{C: &Client{Base: srv.URL, HTTP: srv.Client(), UserAgent: "test"}}
	pg, err := p.Search(context.Background(), "naruto", nil)
	if err != nil {
		t.Fatal(err)
	}
	res := pg.Results
	if len(res) != 1 {
		t.Fatalf("want 1 result, got %d: %+v", len(res), res)
	}
	r := res[0]
	if r.ID != "naruto-bjfend" || r.Slug != "naruto-bjfend" || r.Title != "Naruto" || r.Image != "https://img.example/n.jpg" || r.Format != "TV" || r.Year != 2002 || r.Episodes != 220 {
		t.Errorf("res[0] = %+v", r)
	}
	// Page beyond the single result is empty but reports the total.
	pg2, err := p.Search(context.Background(), "naruto", url.Values{"page": {"2"}, "per_page": {"1"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(pg2.Results) != 0 || pg2.Total != 1 || pg2.HasMore {
		t.Errorf("page2 = %+v", pg2)
	}
	if pg, err := p.Search(context.Background(), " ", nil); err != nil || len(pg.Results) != 0 {
		t.Errorf("empty query: %+v, %v", pg, err)
	}
}

func TestStreamFlixcloudEmbed(t *testing.T) {
	p := NewProvider()
	src := p.Stream(context.Background(), "https://flixcloud.cc/e/abc123?v=1", nil)
	if src.Type != "embed" || src.Source != "" {
		t.Fatalf("src = %+v", src)
	}
	u, err := url.Parse(src.Embed)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	if q.Get("autoPlay") != "true" || q.Get("skI") != "false" || q.Get("skO") != "false" || q.Get("project_r_ts") == "" {
		t.Errorf("embed url not decorated: %s", src.Embed)
	}
	if q.Get("v") != "1" || !strings.HasPrefix(src.Embed, "https://flixcloud.cc/e/abc123?") {
		t.Errorf("original query lost: %s", src.Embed)
	}
	if src := p.Stream(context.Background(), "javascript:alert(1)", nil); src.Type != "embed" || src.Error == "" {
		t.Errorf("invalid url src = %+v", src)
	}
}
