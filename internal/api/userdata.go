package api

import (
	"container/list"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// userdata.go keeps per-viewer state (watch history, episode progress,
// autoplay toggle, recent searches, catalog source, watchlist) server-side in
// memory, keyed by an anonymous cookie, so the browser stores nothing.
// Restarting the server clears it — it's a convenience cache, not user data to
// protect.
//
// The store is bounded: cookies must be valid random IDs, each viewer's state
// is capped in size, and the number of tracked viewers is capped with
// least-recently-used + idle eviction.

const userCookie = "kaze_uid"

const (
	maxWatchlist = 100
	maxHistory   = 20
	maxRecents   = 6

	// userIDLen is the base64url length of a 16-byte random viewer ID.
	userIDLen = 22

	// maxUsers bounds the number of tracked viewers; least-recently-used
	// entries are evicted first.
	maxUsers = 2000

	// maxUserStateBytes bounds the serialized per-viewer state.
	maxUserStateBytes = 64 << 10
	// maxProgressEntries bounds progress[provider][episodeId] entries.
	maxProgressEntries = 1000

	maxUserBodyBytes = 1 << 20
	maxProviderLen   = 64
	maxIDLen         = 128
	maxTitleLen      = 300
	maxImageLen      = 512
	maxQueryLen      = 200
)

// userIdleTTL is how long untouched viewer state is kept (var so tests can
// shorten it).
var userIdleTTL = 7 * 24 * time.Hour

var errInvalidUserState = errors.New("invalid user state")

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

type userEntry struct {
	id       string
	data     *userData
	elem     *list.Element
	lastUsed time.Time
}

type userStore struct {
	mu    sync.Mutex
	users map[string]*userEntry
	order *list.List // front = most recently used
}

func newUserStore() *userStore {
	return &userStore{users: map[string]*userEntry{}, order: list.New()}
}

func newUserData() *userData {
	return &userData{progress: map[string]map[string][2]float64{}, autoplay: true}
}

// viewerStore lazily initializes the viewer store so zero-value test servers
// work.
func (s *server) viewerStore() *userStore {
	s.userOnce.Do(func() {
		if s.users == nil {
			s.users = newUserStore()
		}
	})
	return s.users
}

// lookup returns the live entry for id without creating one.
func (st *userStore) lookup(id string) *userData {
	st.mu.Lock()
	defer st.mu.Unlock()
	e, ok := st.users[id]
	if !ok {
		return nil
	}
	if time.Since(e.lastUsed) > userIdleTTL {
		st.removeLocked(e)
		return nil
	}
	e.lastUsed = time.Now()
	st.order.MoveToFront(e.elem)
	return e.data
}

// get returns the state for id, creating a fresh entry when missing or idle;
// the least-recently-used entry is evicted when the store is full.
func (st *userStore) get(id string) *userData {
	st.mu.Lock()
	defer st.mu.Unlock()
	now := time.Now()
	if e, ok := st.users[id]; ok {
		if now.Sub(e.lastUsed) <= userIdleTTL {
			e.lastUsed = now
			st.order.MoveToFront(e.elem)
			return e.data
		}
		st.removeLocked(e)
	}
	u := newUserData()
	e := &userEntry{id: id, data: u, lastUsed: now}
	e.elem = st.order.PushFront(e)
	st.users[id] = e
	for len(st.users) > maxUsers {
		back := st.order.Back()
		if back == nil {
			break
		}
		oldest := back.Value.(*userEntry)
		if oldest == e {
			break
		}
		st.removeLocked(oldest)
	}
	return u
}

func (st *userStore) removeLocked(e *userEntry) {
	delete(st.users, e.id)
	if e.elem != nil {
		st.order.Remove(e.elem)
		e.elem = nil
	}
}

func validUserID(id string) bool {
	if len(id) != userIDLen {
		return false
	}
	raw, err := base64.RawURLEncoding.DecodeString(id)
	if err != nil || len(raw) != 16 {
		return false
	}
	return base64.RawURLEncoding.EncodeToString(raw) == id
}

func requestUserID(r *http.Request) string {
	if c, err := r.Cookie(userCookie); err == nil && validUserID(c.Value) {
		return c.Value
	}
	return ""
}

// viewer resolves the request's viewer state. Missing or malformed cookies
// get a fresh random ID and a Set-Cookie response header; valid cookies keep
// their ID even when the server has no state for them yet.
func (s *server) viewer(w http.ResponseWriter, r *http.Request) *userData {
	id := requestUserID(r)
	if id == "" {
		id = randomID()
		setUserCookie(w, r, id)
	}
	return s.viewerStore().get(id)
}

func setUserCookie(w http.ResponseWriter, r *http.Request, id string) {
	http.SetCookie(w, &http.Cookie{
		Name:     userCookie,
		Value:    id,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https"),
		MaxAge:   31536000,
	})
}

var fallbackIDCounter atomic.Uint64

func randomID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err == nil {
		return base64.RawURLEncoding.EncodeToString(b)
	}
	// crypto/rand failure is practically impossible; still never return an
	// empty cookie: mix the clock and a counter into the ID bytes.
	binary.BigEndian.PutUint64(b[:8], uint64(time.Now().UnixNano()))
	binary.BigEndian.PutUint64(b[8:], fallbackIDCounter.Add(1))
	return base64.RawURLEncoding.EncodeToString(b)
}

func (s *server) handleUserGet(w http.ResponseWriter, r *http.Request) {
	u := s.viewer(w, r)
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

type userUpdate struct {
	History   *[]HistoryEntry                   `json:"history"`
	Progress  *map[string]map[string][2]float64 `json:"progress"`
	Autoplay  *bool                             `json:"autoplay"`
	Recents   *[]string                         `json:"recents"`
	Source    *string                           `json:"source"`
	Watchlist *[]WatchlistEntry                 `json:"watchlist"`
}

func (s *server) handleUserPost(w http.ResponseWriter, r *http.Request) {
	var body userUpdate
	r.Body = http.MaxBytesReader(w, r.Body, maxUserBodyBytes)
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	var trailing json.RawMessage
	if err := dec.Decode(&trailing); err != io.EOF {
		writeErr(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if err := normalizeUserUpdate(&body); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid user state")
		return
	}
	u := s.viewer(w, r)
	u.mu.Lock()
	defer u.mu.Unlock()
	next := userData{
		history:   u.history,
		progress:  u.progress,
		autoplay:  u.autoplay,
		recents:   u.recents,
		source:    u.source,
		watchlist: u.watchlist,
	}
	if body.History != nil {
		next.history = *body.History
	}
	if body.Progress != nil {
		next.progress = *body.Progress
	}
	if body.Autoplay != nil {
		next.autoplay = *body.Autoplay
	}
	if body.Recents != nil {
		next.recents = *body.Recents
	}
	if body.Source != nil {
		switch v := *body.Source; v {
		case "", "anilist", "jikan":
			next.source = v
		}
	}
	if body.Watchlist != nil {
		next.watchlist = dedupeWatchlist(*body.Watchlist)
	}
	if userStateSize(&next) > maxUserStateBytes {
		writeErr(w, http.StatusBadRequest, "user state too large")
		return
	}
	u.history = next.history
	u.progress = next.progress
	u.autoplay = next.autoplay
	u.recents = next.recents
	u.source = next.source
	u.watchlist = next.watchlist
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// normalizeUserUpdate applies the same truncation caps as before and rejects
// over-long fields or oversized progress maps.
func normalizeUserUpdate(body *userUpdate) error {
	if body.History != nil {
		h := *body.History
		if len(h) > maxHistory {
			h = h[:maxHistory]
		}
		for _, e := range h {
			if len(e.Provider) > maxProviderLen || len(e.AnimeID) > maxIDLen ||
				len(e.Title) > maxTitleLen || len(e.Image) > maxImageLen ||
				len(e.EpisodeID) > maxIDLen || len(e.EpisodeTitle) > maxTitleLen {
				return errInvalidUserState
			}
		}
		body.History = &h
	}
	if body.Progress != nil {
		total := 0
		for prov, eps := range *body.Progress {
			if len(prov) > maxProviderLen {
				return errInvalidUserState
			}
			total += len(eps)
			if total > maxProgressEntries {
				return errInvalidUserState
			}
			for epID := range eps {
				if len(epID) > maxIDLen {
					return errInvalidUserState
				}
			}
		}
	}
	if body.Recents != nil {
		rec := *body.Recents
		if len(rec) > maxRecents {
			rec = rec[:maxRecents]
		}
		for _, s := range rec {
			if len(s) > maxQueryLen {
				return errInvalidUserState
			}
		}
		body.Recents = &rec
	}
	if body.Watchlist != nil {
		w := dedupeWatchlist(*body.Watchlist)
		for _, e := range w {
			if len(e.Provider) > maxProviderLen || len(e.AnimeID) > maxIDLen ||
				len(e.Title) > maxTitleLen || len(e.Image) > maxImageLen {
				return errInvalidUserState
			}
		}
		body.Watchlist = &w
	}
	return nil
}

func userStateSize(u *userData) int {
	b, err := json.Marshal(map[string]any{
		"history":   u.history,
		"progress":  u.progress,
		"autoplay":  u.autoplay,
		"recents":   u.recents,
		"source":    u.source,
		"watchlist": u.watchlist,
	})
	if err != nil {
		return 0
	}
	return len(b)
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
	id := requestUserID(r)
	if id == "" {
		setUserCookie(w, r, randomID())
	} else if u := s.viewerStore().lookup(id); u != nil {
		u.mu.Lock()
		u.history = nil
		u.progress = map[string]map[string][2]float64{}
		u.recents = nil
		u.source = ""
		u.watchlist = nil
		u.mu.Unlock()
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
