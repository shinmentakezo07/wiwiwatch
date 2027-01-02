package jikan

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func resetBreaker(t *testing.T) {
	t.Helper()
	breaker.Lock()
	deadUntil := breaker.deadUntil
	breaker.deadUntil = time.Time{}
	breaker.fails = 0
	breaker.Unlock()
	t.Cleanup(func() {
		breaker.Lock()
		breaker.deadUntil = deadUntil
		breaker.fails = 0
		breaker.Unlock()
	})
}

func TestCircuitBreakerSkipsDeadOrigin(t *testing.T) {
	resetBreaker(t)

	dead := httptest.NewServer(nil)
	dead.Close() // connection refused, fails fast
	good := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer good.Close()

	deadC := &Client{Base: dead.URL, HTTP: dead.Client()}
	goodC := &Client{Base: good.URL, HTTP: good.Client()}
	var out any

	// One success resets the consecutive-failure count.
	for i := 0; i < breakerThreshold-1; i++ {
		if err := deadC.GetJSON(context.Background(), "/dead"+string(rune('a'+i)), &out); err == nil {
			t.Fatal("dead call unexpectedly succeeded")
		}
	}
	if err := goodC.GetJSON(context.Background(), "/good", &out); err != nil {
		t.Fatal(err)
	}
	if err := deadC.GetJSON(context.Background(), "/stillsdead", &out); err == nil || errors.Is(err, errOriginDead) {
		t.Fatalf("breaker should stay closed after a success; err = %v", err)
	}

	// Threshold consecutive network failures open the breaker.
	for i := 0; i < breakerThreshold; i++ {
		if err := deadC.GetJSON(context.Background(), "/fail"+string(rune('a'+i)), &out); err == nil {
			t.Fatal("dead call unexpectedly succeeded")
		}
	}
	if err := deadC.GetJSON(context.Background(), "/after", &out); !errors.Is(err, errOriginDead) {
		t.Fatalf("breaker should be open; err = %v", err)
	}

	// The open gate is only consulted inside get(); a cached good response
	// must still be served.
	if err := goodC.GetJSON(context.Background(), "/good", &out); err != nil {
		t.Fatalf("cached good call failed while breaker open: %v", err)
	}
}
