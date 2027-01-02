package anilist

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestNewClientReadsAnilistBase(t *testing.T) {
	t.Setenv("ANILIST_BASE", "https://mirror.example/")
	c := NewClient()
	if c.Base != "https://mirror.example" {
		t.Errorf("Base = %q, want https://mirror.example", c.Base)
	}
}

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
	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		atomic.AddInt32(&hits, 1)
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = io.WriteString(w, `{"errors":[{"message":"Too Many Requests"}]}`)
	}))
	defer srv.Close()
	oldDelay := anilistRetryDelay
	anilistRetryDelay = time.Millisecond
	defer func() { anilistRetryDelay = oldDelay }()

	c := &Client{Base: srv.URL, HTTP: srv.Client()}
	var out map[string]any
	err := c.Query(context.Background(), "query{}", nil, &out)
	if err == nil || !strings.Contains(err.Error(), "429") {
		t.Fatalf("want HTTP 429 error, got %v", err)
	}
	if n := atomic.LoadInt32(&hits); n != int32(1+anilistMaxRetries) {
		t.Errorf("upstream hits = %d, want %d", n, 1+anilistMaxRetries)
	}
}

func TestQueryRetriesOn429(t *testing.T) {
	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if atomic.AddInt32(&hits, 1) == 1 {
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = io.WriteString(w, `{"errors":[{"message":"Too Many Requests"}]}`)
			return
		}
		_, _ = io.WriteString(w, `{"data":{"ok":true}}`)
	}))
	defer srv.Close()
	oldDelay := anilistRetryDelay
	anilistRetryDelay = time.Millisecond
	defer func() { anilistRetryDelay = oldDelay }()

	c := &Client{Base: srv.URL, HTTP: srv.Client()}
	var out struct {
		OK bool `json:"ok"`
	}
	if err := c.Query(context.Background(), "query{}", nil, &out); err != nil {
		t.Fatalf("want retry to succeed, got %v", err)
	}
	if !out.OK || atomic.LoadInt32(&hits) != 2 {
		t.Errorf("out=%+v hits=%d", out, hits)
	}
}

func TestQueryCapsConcurrency(t *testing.T) {
	var inFlight, maxInFlight int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		n := atomic.AddInt32(&inFlight, 1)
		for {
			m := atomic.LoadInt32(&maxInFlight)
			if n <= m || atomic.CompareAndSwapInt32(&maxInFlight, m, n) {
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
		atomic.AddInt32(&inFlight, -1)
		_, _ = io.WriteString(w, `{"data":{}}`)
	}))
	defer srv.Close()

	c := &Client{Base: srv.URL, HTTP: srv.Client(), sem: make(chan struct{}, 2)}
	done := make(chan error, 6)
	for i := 0; i < 6; i++ {
		go func(i int) {
			var out map[string]any
			done <- c.Query(context.Background(), "query($n:Int){}", map[string]any{"n": i}, &out)
		}(i)
	}
	for i := 0; i < 6; i++ {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	if m := atomic.LoadInt32(&maxInFlight); m > 2 {
		t.Errorf("max in-flight = %d, want <= 2", m)
	}
}

func TestQueryCoalescesIdenticalRequests(t *testing.T) {
	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		atomic.AddInt32(&hits, 1)
		time.Sleep(20 * time.Millisecond)
		_, _ = io.WriteString(w, `{"data":{"ok":true}}`)
	}))
	defer srv.Close()

	c := &Client{Base: srv.URL, HTTP: srv.Client()}
	done := make(chan error, 4)
	for i := 0; i < 4; i++ {
		go func() {
			var out struct {
				OK bool `json:"ok"`
			}
			err := c.Query(context.Background(), "query($x:Int){Page{media}}", map[string]any{"x": 1}, &out)
			if err == nil && !out.OK {
				err = context.Canceled
			}
			done <- err
		}()
	}
	for i := 0; i < 4; i++ {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	if n := atomic.LoadInt32(&hits); n != 1 {
		t.Errorf("upstream hits = %d, want 1 (coalesced)", n)
	}
}

func TestQueryHTTPErrorBodyTruncated(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = io.WriteString(w, strings.Repeat("x", 5000))
	}))
	defer srv.Close()
	c := &Client{Base: srv.URL, HTTP: srv.Client()}
	var out map[string]any
	err := c.Query(context.Background(), "query{}", nil, &out)
	if err == nil {
		t.Fatal("want error")
	}
	if len(err.Error()) > 250 {
		t.Errorf("error body not truncated: len=%d", len(err.Error()))
	}
	if !strings.Contains(err.Error(), "…") {
		t.Errorf("truncated error missing ellipsis: %q", err.Error())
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
