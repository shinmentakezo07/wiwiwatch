package jikan

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestNewClientBase(t *testing.T) {
	t.Setenv("JIKAN_BASE", "")
	if c := NewClient(); c.Base != DefaultBase {
		t.Errorf("default base = %q, want %q", c.Base, DefaultBase)
	}
	if DefaultBase != "https://api.tenrai.org/v1" {
		t.Errorf("DefaultBase = %q, want the Tenrai Jikan-v4 endpoint", DefaultBase)
	}
	t.Setenv("JIKAN_BASE", "https://jikan.example.test/v4/")
	if c := NewClient(); c.Base != "https://jikan.example.test/v4" {
		t.Errorf("env base = %q, want trimmed override", c.Base)
	}
}

func TestGetJSONCachesResponses(t *testing.T) {
	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		_, _ = w.Write([]byte(`{"data":{"ok":true}}`))
	}))
	defer srv.Close()

	c := &Client{Base: srv.URL, HTTP: srv.Client()}
	// Unique path so a repeated `go test -count=2` run does not hit the
	// package-global cache from the previous run.
	path := fmt.Sprintf("/cached-%d", time.Now().UnixNano())
	var out struct {
		Data struct {
			OK bool `json:"ok"`
		} `json:"data"`
	}
	for i := 0; i < 2; i++ {
		if err := c.GetJSON(context.Background(), path, &out); err != nil {
			t.Fatal(err)
		}
		if !out.Data.OK {
			t.Fatalf("call %d: decoded data = %+v", i, out)
		}
	}
	if got := atomic.LoadInt32(&hits); got != 1 {
		t.Errorf("upstream hits = %d, want 1 (second call should be served from cache)", got)
	}
}

func TestRetryDelayHonorsRetryAfter(t *testing.T) {
	oldDelay := jikanRetryDelay
	jikanRetryDelay = 150 * time.Millisecond
	defer func() { jikanRetryDelay = oldDelay }()

	if got := retryDelay(http.Header{"Retry-After": {"2"}}); got != 2*time.Second {
		t.Errorf("Retry-After 2 -> %v, want 2s", got)
	}
	if got := retryDelay(http.Header{"Retry-After": {"bogus"}}); got != jikanRetryDelay {
		t.Errorf("bad Retry-After -> %v, want fallback %v", got, jikanRetryDelay)
	}
	if got := retryDelay(http.Header{}); got != jikanRetryDelay {
		t.Errorf("missing Retry-After -> %v, want fallback %v", got, jikanRetryDelay)
	}
}

func TestFetchRetriesOn429(t *testing.T) {
	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if atomic.AddInt32(&hits, 1) == 1 {
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"status":429,"type":"RateLimitException"}`))
			return
		}
		_, _ = w.Write([]byte(`{"data":{"ok":true}}`))
	}))
	defer srv.Close()

	oldDelay := jikanRetryDelay
	jikanRetryDelay = 5 * time.Millisecond
	defer func() { jikanRetryDelay = oldDelay }()

	c := &Client{Base: srv.URL, HTTP: srv.Client()}
	path := fmt.Sprintf("/retry-%d", time.Now().UnixNano())
	var out struct {
		Data struct {
			OK bool `json:"ok"`
		} `json:"data"`
	}
	if err := c.GetJSON(context.Background(), path, &out); err != nil {
		t.Fatalf("GetJSON after 429 retry: %v", err)
	}
	if got := atomic.LoadInt32(&hits); got != 2 {
		t.Errorf("upstream hits = %d, want 2 (initial 429 + one retry)", got)
	}
	if !out.Data.OK {
		t.Errorf("decoded data = %+v", out)
	}
}
