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
	breaker.probing = false
	breaker.Unlock()
	t.Cleanup(func() {
		breaker.Lock()
		breaker.deadUntil = deadUntil
		breaker.fails = 0
		breaker.probing = false
		breaker.Unlock()
	})
}

func TestCircuitBreakerHalfOpenSingleProbe(t *testing.T) {
	resetBreaker(t)
	breaker.Lock()
	breaker.deadUntil = time.Now().Add(-time.Second)
	breaker.Unlock()
	if !originAlive() {
		t.Fatal("first caller after cooldown should probe")
	}
	if originAlive() {
		t.Fatal("concurrent caller should not probe while the first is in flight")
	}
	abortProbe()
	if !originAlive() {
		t.Fatal("aborted probe should allow a new probe")
	}
	markResult(false)
	if !originAlive() || !originAlive() {
		t.Fatal("closed breaker should admit all callers")
	}
}

func TestCircuitBreakerProbeFailureReopens(t *testing.T) {
	resetBreaker(t)
	for i := 0; i < breakerThreshold; i++ {
		markResult(true)
	}
	breaker.Lock()
	fails := breaker.fails
	deadUntil := breaker.deadUntil
	breaker.Unlock()
	if fails != breakerThreshold {
		t.Errorf("fails = %d, want %d (must not reset when tripping)", fails, breakerThreshold)
	}
	if !time.Now().Before(deadUntil) {
		t.Fatal("breaker should be open")
	}
	// Cooldown elapses; one probe failure re-opens immediately.
	breaker.Lock()
	breaker.deadUntil = time.Now().Add(-time.Second)
	breaker.Unlock()
	if !originAlive() {
		t.Fatal("probe not admitted after cooldown")
	}
	markResult(true)
	if originAlive() {
		t.Fatal("failed probe should re-open breaker immediately")
	}
}

func TestBodyReadErrorCountsAsNetworkFailure(t *testing.T) {
	resetBreaker(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "1000")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"data":`))
	}))
	defer srv.Close()
	c := &Client{Base: srv.URL, HTTP: srv.Client()}
	var out any
	if err := c.GetJSON(context.Background(), "/truncated", &out); err == nil {
		t.Fatal("truncated body should error")
	}
	breaker.Lock()
	fails := breaker.fails
	breaker.Unlock()
	if fails != 1 {
		t.Errorf("fails = %d, want 1 after body read error", fails)
	}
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
