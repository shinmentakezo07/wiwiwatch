package anilist

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func newTestProvider(srv *httptest.Server) *Provider {
	return &Provider{C: &Client{Base: srv.URL, HTTP: srv.Client()}}
}

func catalogBody() string {
	return `{"data":{"Page":{"pageInfo":{"total":2,"perPage":20,"currentPage":1,"lastPage":1,"hasNextPage":true},"media":[
		{"id":1,"idMal":30,"title":{"romaji":"Cowboy Bebop","english":"Cowboy Bebop"},"coverImage":{"extraLarge":"https://img/1.jpg"},
		 "format":"TV","status":"FINISHED","seasonYear":1998,"episodes":26,"averageScore":89,
		 "description":"Space bounty hunters.","genres":["Action","Sci-Fi"]},
		{"id":2,"idMal":16498,"title":{"romaji":"Shingeki no Kyojin","english":"Attack on Titan"},"coverImage":{"extraLarge":"https://img/2.jpg"},
		 "format":"TV","status":"RELEASING","seasonYear":2013,"episodes":25,"averageScore":85,
		 "description":"","genres":[]}]}}}`
}

func TestCatalogTop(t *testing.T) {
	var sent string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		sent = string(b)
		_, _ = io.WriteString(w, catalogBody())
	}))
	defer srv.Close()

	p := newTestProvider(srv)
	page, err := p.Catalog(context.Background(), "top", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(sent, `"perPage":12`) || !strings.Contains(sent, "SCORE_DESC") {
		t.Errorf("query = %s", sent)
	}
	if len(page.Results) != 2 || page.Page != 1 || !page.HasMore || page.Total != 2 {
		t.Fatalf("page = %+v", page)
	}
	r := page.Results[0]
	if r.ID != "1" || r.Title != "Cowboy Bebop" || r.Image != "https://img/1.jpg" {
		t.Errorf("results[0] = %+v", r)
	}
	if r.Format != "TV" || r.Status != "finished" || r.Year != 1998 || r.Episodes != 26 {
		t.Errorf("results[0] metadata = %+v", r)
	}
	if len(r.Genres) != 2 || r.Description != "Space bounty hunters." {
		t.Errorf("results[0] description/genres = %q %v", r.Description, r.Genres)
	}
	// Empty description/genres stay empty, not HTML or junk.
	if page.Results[1].Description != "" || len(page.Results[1].Genres) != 0 {
		t.Errorf("results[1] = %+v", page.Results[1])
	}
}

func TestCatalogUnknownSectionIsTop(t *testing.T) {
	var sent string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		sent = string(b)
		_, _ = io.WriteString(w, catalogBody())
	}))
	defer srv.Close()

	if _, err := newTestProvider(srv).Catalog(context.Background(), "bogus", nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(sent, "SCORE_DESC") {
		t.Errorf("unknown section should fall back to top; query = %s", sent)
	}
}

func TestCatalogSections(t *testing.T) {
	cases := map[string][]string{
		"trending": {"TRENDING_DESC"},
		"popular":  {"POPULARITY_DESC"},
		"new":      {"START_DATE_DESC", "RELEASING"},
		"upcoming": {"POPULARITY_DESC", "NOT_YET_RELEASED"},
		"latest":   {"SCORE_DESC"},
	}
	for section, wants := range cases {
		var sent string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			b, _ := io.ReadAll(r.Body)
			sent = string(b)
			_, _ = io.WriteString(w, catalogBody())
		}))
		p := newTestProvider(srv)
		if _, err := p.Catalog(context.Background(), section, nil); err != nil {
			t.Fatalf("%s: %v", section, err)
		}
		for _, want := range wants {
			if !strings.Contains(sent, want) {
				t.Errorf("%s: want %s in query %s", section, want, sent)
			}
		}
		srv.Close()
	}
}

func TestCatalogPagination(t *testing.T) {
	var sentPage string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		sent := string(b)
		sentPage = ""
		if i := strings.Index(sent, `"page":`); i >= 0 {
			rest := sent[i+len(`"page":`):]
			end := strings.IndexAny(rest, ",}")
			sentPage = strings.TrimSpace(rest[:end])
		}
		_, _ = io.WriteString(w, catalogBody())
	}))
	defer srv.Close()

	opts := url.Values{"page": {"3"}, "per_page": {"20"}}
	page, err := newTestProvider(srv).Catalog(context.Background(), "top", opts)
	if err != nil {
		t.Fatal(err)
	}
	if sentPage != "3" {
		t.Errorf("GraphQL page = %q", sentPage)
	}
	if page.Page != 3 {
		t.Errorf("page = %+v", page)
	}
}

func TestMalformedPerPageDoesNotPanic(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"data":{"Page":{"pageInfo":{"total":10,"perPage":0,"currentPage":1,"hasNextPage":false},"media":[]}}}`)
	}))
	defer srv.Close()

	page, err := newTestProvider(srv).Catalog(context.Background(), "top", nil)
	if err != nil {
		t.Fatal(err)
	}
	if page.TotalPages != 0 {
		t.Errorf("totalPages = %d, want 0", page.TotalPages)
	}
}

func TestSearch(t *testing.T) {
	var sent string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		sent = string(b)
		_, _ = io.WriteString(w, catalogBody())
	}))
	defer srv.Close()

	p := newTestProvider(srv)
	page, err := p.Search(context.Background(), "cowboy", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(sent, `"search":"cowboy"`) {
		t.Errorf("query = %s", sent)
	}
	if len(page.Results) != 2 || page.Results[0].ID != "1" {
		t.Errorf("page = %+v", page)
	}
}

func TestSearchAliases(t *testing.T) {
	var sent string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		sent = string(b)
		_, _ = io.WriteString(w, `{"data":{"Page":{"pageInfo":{"total":1,"perPage":12,"currentPage":1,"hasNextPage":false},"media":[
			{"id":16498,"title":{"romaji":"Shingeki no Kyojin","english":"Attack on Titan","native":"進撃の巨人","userPreferred":"Shingeki no Kyojin"},
			 "synonyms":["AoT","SnK"],"coverImage":{"extraLarge":"https://img/aot.jpg"},"format":"TV","status":"FINISHED","seasonYear":2013,"episodes":25,"description":"Titans.","genres":["Action"]}]}}}`)
	}))
	defer srv.Close()

	page, err := newTestProvider(srv).Search(context.Background(), "attack on titan", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(sent, "synonyms") || !strings.Contains(sent, "native") || !strings.Contains(sent, "userPreferred") {
		t.Errorf("query missing alias fields: %s", sent)
	}
	if len(page.Results) != 1 {
		t.Fatalf("results = %+v", page.Results)
	}
	r := page.Results[0]
	if r.Title != "Attack on Titan" {
		t.Errorf("title = %q", r.Title)
	}
	want := []string{"Shingeki no Kyojin", "AoT", "SnK", "進撃の巨人"}
	if len(r.Aliases) != len(want) {
		t.Fatalf("aliases = %+v, want %v", r.Aliases, want)
	}
	for i, w := range want {
		if r.Aliases[i] != w {
			t.Errorf("aliases[%d] = %q, want %q (all: %v)", i, r.Aliases[i], w, r.Aliases)
		}
	}
}

func TestSearchNumericQueryResolvesByID(t *testing.T) {
	var sent string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		sent = string(b)
		_, _ = io.WriteString(w, `{"data":{"Media":{"id":20996,"title":{"romaji":"Re:Zero kara Hajimeru Isekai Seikatsu","english":"Re:ZERO -Starting Life in Another World-"},"coverImage":{"extraLarge":"https://img/20996.jpg"},"format":"TV","status":"FINISHED","seasonYear":2016,"episodes":25,"description":"Subaru.","genres":["Drama"]}}}`)
	}))
	defer srv.Close()

	page, err := newTestProvider(srv).Search(context.Background(), "20996", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(sent, "Media(id:") || !strings.Contains(sent, `"id":20996`) {
		t.Errorf("query = %s", sent)
	}
	if len(page.Results) != 1 || page.Results[0].ID != "20996" {
		t.Fatalf("page = %+v", page)
	}
	// Unknown IDs answer with an empty page, not an error.
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"data":{"Media":null}}`)
	}))
	defer srv2.Close()
	page, err = newTestProvider(srv2).Search(context.Background(), "999999", nil)
	if err != nil || len(page.Results) != 0 {
		t.Errorf("unknown id: page = %+v err = %v", page, err)
	}
}

func TestSearchEmptyQuery(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Error("should not hit upstream")
	}))
	defer srv.Close()

	page, err := newTestProvider(srv).Search(context.Background(), "  ", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Results) != 0 {
		t.Errorf("want empty page, got %+v", page)
	}
}

func TestEpisodesFromStreamingEpisodes(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"data":{"Media":{"streamingEpisodes":[
			{"title":"Episode 1 - Romance","thumbnail":"https://example.com/ep1.jpg"},
			{"title":"Episode 2 - Stray Dog Strut","thumbnail":null}]}}}`)
	}))
	defer srv.Close()

	eps, err := newTestProvider(srv).Episodes(context.Background(), "1", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(eps) != 2 {
		t.Fatalf("want 2 episodes, got %+v", eps)
	}
	if eps[0].Number != 1 || eps[0].Title != "Romance" || eps[0].Image != "https://example.com/ep1.jpg" {
		t.Errorf("eps[0] = %+v", eps[0])
	}
	if eps[1].Number != 2 || eps[1].Title != "Stray Dog Strut" || eps[1].Image != "" {
		t.Errorf("eps[1] = %+v", eps[1])
	}
}

func TestEpisodesFallbackNumbering(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"data":{"Media":{"episodes":12,"streamingEpisodes":[]}}}`)
	}))
	defer srv.Close()

	eps, err := newTestProvider(srv).Episodes(context.Background(), "1", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(eps) != 12 || eps[0].Number != 1 || eps[11].Number != 12 {
		t.Errorf("eps = %+v (len %d)", eps, len(eps))
	}
}

func TestServersAndStreamAreMetadataOnly(t *testing.T) {
	p := &Provider{}
	if _, err := p.Servers(context.Background(), "1", nil); err == nil {
		t.Error("Servers should error: metadata provider")
	}
	src := p.Stream(context.Background(), "https://example.com/x", nil)
	if src.Error == "" {
		t.Errorf("Stream should return error source, got %+v", src)
	}
}

func TestInfoCapabilities(t *testing.T) {
	info := (&Provider{}).Info()
	if info.Name != "anilist" {
		t.Errorf("name = %q", info.Name)
	}
	for _, c := range []string{"search", "catalog", "episodes"} {
		if strings.Join(info.Capabilities, ",") == "" || !strings.Contains(strings.Join(info.Capabilities, ","), c) {
			t.Errorf("missing capability %q in %v", c, info.Capabilities)
		}
	}
	for _, c := range []string{"servers", "resolve"} {
		if strings.Contains(strings.Join(info.Capabilities, ","), c) {
			t.Errorf("should not claim streaming capability %q", c)
		}
	}
}
