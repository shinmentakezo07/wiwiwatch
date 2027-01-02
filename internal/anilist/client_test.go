package anilist

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestQuerySendsGraphQLAndParses(t *testing.T) {
	var body []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ = io.ReadAll(r.Body)
		_, _ = io.WriteString(w, `{"data":{"media":{"id":1,"title":{"english":"Cowboy Bebop"}}}}`)
	}))
	defer srv.Close()

	c := &Client{Base: srv.URL, HTTP: srv.Client()}
	var out struct {
		Media struct {
			ID    int `json:"id"`
			Title struct {
				English string `json:"english"`
			} `json:"title"`
		} `json:"media"`
	}
	err := c.Query(context.Background(), "query ($id:Int){Media(id:$id){id title{english}}}", map[string]any{"id": 1}, &out)
	if err != nil {
		t.Fatal(err)
	}
	if out.Media.ID != 1 || out.Media.Title.English != "Cowboy Bebop" {
		t.Errorf("parsed = %+v", out.Media)
	}
	if !strings.Contains(string(body), `"query"`) || !strings.Contains(string(body), `"variables":{"id":1}`) {
		t.Errorf("request body = %s", body)
	}
}

func TestQueryHTTPError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = io.WriteString(w, `{"errors":[{"message":"Too Many Requests"}]}`)
	}))
	defer srv.Close()

	c := &Client{Base: srv.URL, HTTP: srv.Client()}
	var out map[string]any
	err := c.Query(context.Background(), "query{}", nil, &out)
	if err == nil || !strings.Contains(err.Error(), "429") {
		t.Fatalf("want HTTP 429 error, got %v", err)
	}
}

func TestQueryGraphQLError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"errors":[{"message":"Syntax error"}]}`)
	}))
	defer srv.Close()

	c := &Client{Base: srv.URL, HTTP: srv.Client()}
	var out map[string]any
	err := c.Query(context.Background(), "query{}", nil, &out)
	if err == nil || !strings.Contains(err.Error(), "Syntax error") {
		t.Fatalf("want GraphQL error, got %v", err)
	}
}
