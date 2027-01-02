package api

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"sync"
)

// userdata.go keeps per-viewer state (watch history, episode progress,
// autoplay toggle, recent searches, catalog source, watchlist) server-side in
// memory, keyed by an anonymous cookie, so the browser stores nothing.
// Restarting the server clears it — it's a convenience cache, not user data to
// protect.

const userCookie = "kaze_uid"

const maxWatchlist = 100

// HistoryEntry mirrors the frontend's continue-watching row; field names match
// the JSON the browser already sends.
type HistoryEntry struct {
	Provider      string  `json:"provider"`
	AnimeID       string  `json:"animeId"`
	Title         string  `json:"title"`
	Image         string  `json:"image,omitempty"`
	EpisodeID     string  `json:"episodeId"`
	EpisodeNumber int     `json:"episodeNumber"`
	EpisodeTitle  string  `json:"episodeTitle,omitempty"`
	Progress      float64 `json:"progress"`
	Duration      float64 `json:"duration"`
	UpdatedAt     int64   `json:"updatedAt"`
}

// WatchlistEntry identifies one title saved to the viewer's watchlist.
type WatchlistEntry struct {
	Provider string `json:"provider"`
	AnimeID  string `json:"animeId"`
	Title    string `json:"title"`
	Image    string `json:"image,omitempty"`
}

type userData struct {
	mu        sync.Mutex
	history   []HistoryEntry                   // newest first
	progress  map[string]map[string][2]float64 // provider -> episodeId -> {time, duration}
	autoplay  bool
	recents   []string
	source    string // catalog source preference: "", "anilist" or "jikan"
	watchlist []WatchlistEntry
}

type userStore struct {
	mu    sync.Mutex
	users map[string]*userData
}

func newUserData() *userData {
	return &userData{progress: map[string]map[string][2]float64{}, autoplay: true}
}

func (s *server) user(r *http.Request) *userData {
	s.userOnce.Do(func() { s.users = &userStore{users: map[string]*userData{}} })
	if c, err := r.Cookie(userCookie); err == nil && c.Value != "" {
		s.users.mu.Lock()
		u, ok := s.users.users[c.Value]
		if !ok {
			u = newUserData()
			s.users.users[c.Value] = u
		}
		s.users.mu.Unlock()
		return u
	}
	// No cookie yet: caller sets one via ensureUserCookie.
	return newUserData()
}

// ensureUserCookie assigns an ID when missing and returns it so handlers can
// set the cookie on the response.
func ensureUserCookie(w http.ResponseWriter, r *http.Request) string {
	if c, err := r.Cookie(userCookie); err == nil && c.Value != "" {
		return c.Value
	}
	id := randomID()
	http.SetCookie(w, &http.Cookie{
		Name:     userCookie,
		Value:    id,
		Path:     "/",
		HttpOnly: true,
		MaxAge:   31536000,
	})
	return id
}

// registerUser binds a fresh ID to its data after a first write without a cookie.
func (s *server) registerUser(id string, u *userData) {
	s.userOnce.Do(func() { s.users = &userStore{users: map[string]*userData{}} })
	s.users.mu.Lock()
	s.users.users[id] = u
	s.users.mu.Unlock()
}

func randomID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

func (s *server) handleUserGet(w http.ResponseWriter, r *http.Request) {
	u := s.user(r)
	id := ensureUserCookie(w, r)
	s.registerUser(id, u)
	u.mu.Lock()
	defer u.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{
		"history":   u.history,
		"progress":  u.progress,
		"autoplay":  u.autoplay,
		"recents":   u.recents,
		"source":    u.source,
		"watchlist": u.watchlist,
	})
}

func (s *server) handleUserPost(w http.ResponseWriter, r *http.Request) {
	var body struct {
		History   *[]HistoryEntry                   `json:"history"`
		Progress  *map[string]map[string][2]float64 `json:"progress"`
		Autoplay  *bool                             `json:"autoplay"`
		Recents   *[]string                         `json:"recents"`
		Source    *string                           `json:"source"`
		Watchlist *[]WatchlistEntry                 `json:"watchlist"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	u := s.user(r)
	id := ensureUserCookie(w, r)
	s.registerUser(id, u)
	u.mu.Lock()
	defer u.mu.Unlock()
	if body.History != nil {
		if len(*body.History) > 20 {
			*body.History = (*body.History)[:20]
		}
		u.history = *body.History
	}
	if body.Progress != nil {
		u.progress = *body.Progress
	}
	if body.Autoplay != nil {
		u.autoplay = *body.Autoplay
	}
	if body.Recents != nil {
		if len(*body.Recents) > 6 {
			*body.Recents = (*body.Recents)[:6]
		}
		u.recents = *body.Recents
	}
	if body.Source != nil {
		switch v := *body.Source; v {
		case "", "anilist", "jikan":
			u.source = v
		}
	}
	if body.Watchlist != nil {
		u.watchlist = dedupeWatchlist(*body.Watchlist)
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// dedupeWatchlist drops entries without a provider or animeId, keeps the first
// entry for each provider+animeId pair and caps the list at maxWatchlist entries.
func dedupeWatchlist(entries []WatchlistEntry) []WatchlistEntry {
	seen := make(map[string]struct{}, len(entries))
	out := make([]WatchlistEntry, 0, min(len(entries), maxWatchlist))
	for _, e := range entries {
		if e.Provider == "" || e.AnimeID == "" {
			continue
		}
		key := e.Provider + "\x00" + e.AnimeID
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, e)
		if len(out) == maxWatchlist {
			break
		}
	}
	return out
}

// handleUserDelete clears all of the viewer's state. Single-entry removal
// happens client-side — the SPA keeps its own copy and POSTs the result.
func (s *server) handleUserDelete(w http.ResponseWriter, r *http.Request) {
	u := s.user(r)
	_ = ensureUserCookie(w, r)
	u.mu.Lock()
	defer u.mu.Unlock()
	u.history = nil
	u.progress = map[string]map[string][2]float64{}
	u.recents = nil
	u.source = ""
	u.watchlist = nil
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
