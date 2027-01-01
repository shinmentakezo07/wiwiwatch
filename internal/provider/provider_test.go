package provider

import (
	"strings"
	"testing"
)

func TestUpstreamError(t *testing.T) {
	cf := []byte("<!DOCTYPE html><html><title>Attention Required! | Cloudflare</title></html>")
	got := UpstreamError(403, "text/html; charset=UTF-8", cf)
	if strings.Contains(got, "<") || !strings.Contains(got, "Cloudflare") {
		t.Errorf("cloudflare error = %q", got)
	}
	got = UpstreamError(404, "text/html", []byte("<html>not found</html>"))
	if got != "HTTP 404 (HTML response instead of data)" {
		t.Errorf("html error = %q", got)
	}
	got = UpstreamError(400, "application/json", []byte(`{"error":"bad request"}`))
	if !strings.HasPrefix(got, "HTTP 400: ") || !strings.Contains(got, "bad request") {
		t.Errorf("json error = %q", got)
	}
}
