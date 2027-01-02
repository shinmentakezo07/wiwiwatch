package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func userRequest(method, id, body string) *http.Request {
	var r *http.Request
	if body == "" {
		r = httptest.NewRequest(method, "/api/user", nil)
	} else {
		r = httptest.NewRequest(method, "/api/user", strings.NewReader(body))
	}
	if id != "" {
		r.AddCookie(&http.Cookie{Name: userCookie, Value: id})
	}
	return r
}

func getUser(t *testing.T, s *server, id string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	s.handleUserGet(rec, userRequest(http.MethodGet, id, ""))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/user status=%d body=%s", rec.Code, rec.Body.String())
	}
	return rec
}

func postUser(t *testing.T, s *server, id, body string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	s.handleUserPost(rec, userRequest(http.MethodPost, id, body))
	return rec
}

func TestUserCookieValidationAndFlags(t *testing.T) {
	s := &server{}

	// Missing cookie: a valid random ID is issued with HttpOnly + SameSite=Lax.
	rec := httptest.NewRecorder()
	s.handleUserGet(rec, userRequest(http.MethodGet, "", ""))
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d", rec.Code)
	}
	var cookie *http.Cookie
	for _, c := range rec.Result().Cookies() {
		if c.Name == userCookie {
			cookie = c
		}
	}
	if cookie == nil {
		t.Fatal("no kaze_uid cookie issued")
	}
	if !validUserID(cookie.Value) || len(cookie.Value) != userIDLen {
		t.Errorf("issued cookie %q is not a valid viewer ID", cookie.Value)
	}
	if !cookie.HttpOnly || cookie.SameSite != http.SameSiteLaxMode || cookie.Secure {
		t.Errorf("cookie flags = %+v", cookie)
	}

	// Arbitrary attacker-chosen cookie values are rejected and replaced.
	attacker := "attacker-chosen-arbitrary-value-123"
	sa := &server{}
	rec = httptest.NewRecorder()
	sa.handleUserGet(rec, userRequest(http.MethodGet, attacker, ""))
	if rec.Code != http.StatusOK {
		t.Fatalf("attacker cookie status=%d", rec.Code)
	}
	var replaced string
	for _, c := range rec.Result().Cookies() {
		if c.Name == userCookie {
			replaced = c.Value
		}
	}
	if replaced == "" || replaced == attacker || !validUserID(replaced) {
		t.Errorf("attacker cookie not replaced: %q", replaced)
	}
	st := sa.viewerStore()
	st.mu.Lock()
	_, registered := st.users[attacker]
	n := len(st.users)
	st.mu.Unlock()
	if registered {
		t.Error("attacker-chosen cookie registered in store")
	}
	if n != 1 {
		t.Errorf("store has %d entries for malformed cookie, want 1", n)
	}

	// HTTPS-terminated requests get Secure cookies.
	req := userRequest(http.MethodGet, "", "")
	req.Header.Set("X-Forwarded-Proto", "https")
	rec = httptest.NewRecorder()
	s.handleUserGet(rec, req)
	secure := false
	for _, c := range rec.Result().Cookies() {
		if c.Name == userCookie {
			secure = c.Secure
		}
	}
	if !secure {
		t.Error("cookie behind HTTPS proxy should be Secure")
	}
}

func TestValidUserID(t *testing.T) {
	if !validUserID(randomID()) {
		t.Error("randomID is not valid")
	}
	for _, bad := range []string{"", "attacker", strings.Repeat("a", 21), strings.Repeat("a", 23), strings.Repeat("!", 22)} {
		if validUserID(bad) {
			t.Errorf("validUserID(%q) = true, want false", bad)
		}
	}
}

func TestUserStoreBoundsAndEvictsLRU(t *testing.T) {
	s := &server{}
	first := randomID()
	rec := postUser(t, s, first, `{"history":[{"provider":"p","animeId":"1","title":"First","episodeId":"e","episodeNumber":1,"progress":0,"duration":1,"updatedAt":1}]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("post first status=%d body=%s", rec.Code, rec.Body.String())
	}
	var second string
	for i := 0; i < maxUsers-1; i++ {
		id := randomID()
		if i == 0 {
			second = id
		}
		getUser(t, s, id)
	}
	// Touch the first viewer so it becomes most recently used.
	getUser(t, s, first)
	extra := randomID()
	getUser(t, s, extra)

	st := s.viewerStore()
	st.mu.Lock()
	n := len(st.users)
	_, firstOK := st.users[first]
	_, secondOK := st.users[second]
	_, extraOK := st.users[extra]
	st.mu.Unlock()
	if n != maxUsers {
		t.Errorf("store size = %d, want %d", n, maxUsers)
	}
	if !firstOK || !extraOK {
		t.Errorf("recent viewers missing: first=%v extra=%v", firstOK, extraOK)
	}
	if secondOK {
		t.Error("least-recently-used viewer was not evicted")
	}

	rec = getUser(t, s, first)
	if !strings.Contains(rec.Body.String(), `"title":"First"`) {
		t.Errorf("first viewer state lost: %s", rec.Body.String())
	}
}

func TestUserStoreIdleExpiry(t *testing.T) {
	oldTTL := userIdleTTL
	userIdleTTL = 30 * time.Millisecond
	defer func() { userIdleTTL = oldTTL }()

	s := &server{}
	id := randomID()
	if rec := postUser(t, s, id, `{"recents":["naruto"]}`); rec.Code != http.StatusOK {
		t.Fatalf("post status=%d", rec.Code)
	}
	time.Sleep(40 * time.Millisecond)
	rec := getUser(t, s, id)
	if strings.Contains(rec.Body.String(), "naruto") {
		t.Errorf("idle viewer state not expired: %s", rec.Body.String())
	}
}

func TestUserStateValidationAndCaps(t *testing.T) {
	s := &server{}
	id := randomID()
	getUser(t, s, id) // register

	// Trailing garbage is rejected with a generic error.
	rec := postUser(t, s, id, `{"autoplay":false}TRAILING-GARBAGE`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("trailing garbage status=%d, want 400", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "invalid JSON body") {
		t.Errorf("error = %s", rec.Body.String())
	}
	if body := getUser(t, s, id).Body.String(); !strings.Contains(body, `"autoplay":true`) {
		t.Errorf("rejected update mutated state: %s", body)
	}

	// Oversized bodies return a generic validation error, not raw decoder text.
	big := `{"recents":["` + strings.Repeat("x", maxUserBodyBytes+10) + `"]}`
	rec = postUser(t, s, id, big)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("oversized body status=%d, want 400", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "unexpected EOF") || !strings.Contains(rec.Body.String(), "invalid JSON body") {
		t.Errorf("oversized error = %s", rec.Body.String())
	}

	// Over-long fields are rejected.
	if rec = postUser(t, s, id, `{"recents":["`+strings.Repeat("a", maxQueryLen+1)+`"]}`); rec.Code != http.StatusBadRequest {
		t.Errorf("long recents status=%d, want 400", rec.Code)
	}

	// Too many progress entries are rejected.
	m := make(map[string][2]float64, maxProgressEntries+1)
	for i := 0; i <= maxProgressEntries; i++ {
		m[fmt.Sprintf("ep-%d", i)] = [2]float64{1, 2}
	}
	payload, err := json.Marshal(map[string]any{"progress": map[string]any{"p": m}})
	if err != nil {
		t.Fatal(err)
	}
	if rec = postUser(t, s, id, string(payload)); rec.Code != http.StatusBadRequest {
		t.Errorf("too many progress entries status=%d, want 400 (body=%s)", rec.Code, rec.Body.String())
	}

	// History still truncates to 20 entries.
	hist := make([]HistoryEntry, 0, 25)
	for i := 0; i < 25; i++ {
		hist = append(hist, HistoryEntry{Provider: "p", AnimeID: "1", Title: "T", EpisodeID: "e"})
	}
	payload, _ = json.Marshal(map[string]any{"history": hist})
	if rec = postUser(t, s, id, string(payload)); rec.Code != http.StatusOK {
		t.Fatalf("history truncation status=%d body=%s", rec.Code, rec.Body.String())
	}
	var state struct {
		History []HistoryEntry `json:"history"`
	}
	if err := json.Unmarshal(getUser(t, s, id).Body.Bytes(), &state); err != nil {
		t.Fatal(err)
	}
	if len(state.History) != maxHistory {
		t.Errorf("history len=%d, want %d", len(state.History), maxHistory)
	}

	// State whose serialized form exceeds the byte cap is rejected as a whole.
	watch := make([]WatchlistEntry, 0, maxWatchlist)
	for i := 0; i < maxWatchlist; i++ {
		watch = append(watch, WatchlistEntry{
			Provider: "provider-" + strings.Repeat("p", 20),
			AnimeID:  fmt.Sprintf("anime-%d-%s", i, strings.Repeat("i", 50)),
			Title:    strings.Repeat("t", maxTitleLen),
			Image:    "https://img/" + strings.Repeat("g", maxImageLen-20),
		})
	}
	payload, _ = json.Marshal(map[string]any{"watchlist": watch})
	if rec = postUser(t, s, id, string(payload)); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "too large") {
		t.Errorf("oversized state status=%d body=%s, want 400 too large", rec.Code, rec.Body.String())
	}
}
