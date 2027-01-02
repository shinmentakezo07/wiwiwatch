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

func TestAliasesAndTitles(t *testing.T) {
	aliases := Aliases("Attack on Titan", "Shingeki no Kyojin", "attack on titan", "  ", "AoT", "Shingeki no Kyojin")
	if len(aliases) != 2 || aliases[0] != "Shingeki no Kyojin" || aliases[1] != "AoT" {
		t.Errorf("Aliases = %+v", aliases)
	}
	r := SearchResult{Title: "Attack on Titan", Aliases: aliases}
	titles := r.Titles()
	if len(titles) != 3 || titles[0] != "Attack on Titan" || titles[1] != "Shingeki no Kyojin" || titles[2] != "AoT" {
		t.Errorf("Titles = %+v", titles)
	}
}
