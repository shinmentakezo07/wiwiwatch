package provider

import (
	"math"
	"net/url"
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

func TestPaginateHugePageDoesNotPanic(t *testing.T) {
	all := []SearchResult{{ID: "1"}, {ID: "2"}, {ID: "3"}}
	for _, page := range []int{math.MaxInt, math.MaxInt / 2, 1 << 62, math.MaxInt - 1} {
		pg := Paginate(all, page, 12, len(all))
		if len(pg.Results) != 0 {
			t.Errorf("page=%d results=%d, want 0", page, len(pg.Results))
		}
		if pg.HasMore {
			t.Errorf("page=%d hasMore=true, want false", page)
		}
		if pg.TotalPages != 1 {
			t.Errorf("page=%d totalPages=%d, want 1", page, pg.TotalPages)
		}
	}
	// Huge perPage must not overflow end/totalPages either.
	pg := Paginate(all, 1, math.MaxInt, len(all))
	if len(pg.Results) != len(all) {
		t.Errorf("huge perPage results=%d, want %d", len(pg.Results), len(all))
	}
	if pg.TotalPages != 1 {
		t.Errorf("huge perPage totalPages=%d, want 1", pg.TotalPages)
	}
	empty := Paginate(nil, 1, 12, 0)
	if len(empty.Results) != 0 || empty.TotalPages != 0 {
		t.Errorf("empty paginate = %+v", empty)
	}
}

func TestPageOptsClampsPage(t *testing.T) {
	page, perPage := PageOpts(url.Values{"page": {"9223372036854775807"}, "per_page": {"1000001"}}, 25)
	if page != maxPage {
		t.Errorf("page = %d, want %d", page, maxPage)
	}
	if perPage != 25 {
		t.Errorf("perPage = %d, want 25", perPage)
	}
	page, perPage = PageOpts(url.Values{"page": {"-5"}, "per_page": {"0"}}, 25)
	if page != 1 || perPage != 12 {
		t.Errorf("defaults = %d/%d, want 1/12", page, perPage)
	}
	page, perPage = PageOpts(url.Values{"page": {"3"}, "per_page": {"10"}}, 25)
	if page != 3 || perPage != 10 {
		t.Errorf("valid = %d/%d, want 3/10", page, perPage)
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
