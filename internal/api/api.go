// Package api exposes the provider-neutral HTTP gateway: one normalized
// surface over every streaming backend (aniwatch, miruro, …), the shared HLS
// proxy, and the embedded test UI.
package api

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"regexp"
	"runtime/debug"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"aniwatchproxy/internal/anilist"
	"aniwatchproxy/internal/aniwatch"
	"aniwatchproxy/internal/aniyan"
	"aniwatchproxy/internal/cache"
	"aniwatchproxy/internal/hls"
	"aniwatchproxy/internal/httpx"
	"aniwatchproxy/internal/jikan"
	"aniwatchproxy/internal/miruro"
	"aniwatchproxy/internal/provider"
	"aniwatchproxy/internal/reanime"
	"aniwatchproxy/internal/titlematch"
)

//go:embed all:web/dist
var webDist embed.FS

var (
	digitsRe = regexp.MustCompile(`^\d+$`)
	// No overall timeout (HLS segments stream until finished), but fail fast on
	// dead upstreams instead of hanging handlers forever.
	streamTransport = &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          64,
		MaxIdleConnsPerHost:   16,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
	}
)

type server struct {
	providers  map[string]provider.Provider
	hlsAllowed []string // empty = allow any host (HLS_ALLOWED_HOSTS unset)

	searchCache  *cache.Cache[provider.SearchPage]
	episodeCache *cache.Cache[[]provider.Episode]
	thumbCache   *cache.Cache[map[int]string]

	searchOnce  sync.Once
	episodeOnce sync.Once
	thumbOnce   sync.Once

	// searchFlight/episodeFlight collapse concurrent identical cache-miss
	// calls into one upstream request; see cachedSearch/cachedEpisodes.
	searchFlight  cache.Group[provider.SearchPage]
	episodeFlight cache.Group[[]provider.Episode]

	// hlsLimiter throttles handleHLS per client IP. Lazily initialized via
	// hlsLimiterOnce so zero-value test servers still limit.
	hlsLimiter     *httpx.Limiter
	hlsLimiterOnce sync.Once

	// hlsClient fetches HLS playlists/segments; its redirect policy re-checks
	// this server's host allowlist. Lazily initialized like hlsLimiter.
	hlsClient     *http.Client
	hlsClientOnce sync.Once

	// Per-viewer state (history, progress, prefs) in memory, keyed by the
	// kaze_uid cookie; see userdata.go.
	userOnce sync.Once
	users    *userStore
}

const (
	searchCacheTTL  = 10 * time.Minute
	episodeCacheTTL = 10 * time.Minute

	// defaultMaxSegmentBytes bounds a single HLS segment response; override
	// with HLS_MAX_SEGMENT_BYTES. Generous for one segment/init chunk.
	defaultMaxSegmentBytes int64 = 64 << 20

	// maxPlaylistBytes bounds one HLS playlist response; larger playlists are
	// rejected instead of silently truncated.
	maxPlaylistBytes int64 = 5 << 20

	// defaultHLSClientRPS throttles handleHLS per client IP; override with
	// HLS_CLIENT_RPS.
	defaultHLSClientRPS = 20
)

// providerRequestTimeout bounds a single-provider request (var so tests can
// shorten it). Providers may chain several upstream calls per request.
var providerRequestTimeout = 20 * time.Second

var errHLSBlockedIP = errors.New("host resolves to a private or reserved address")

// searchCacheKey builds a cache key from normalized paging values and only the
// provider-relevant opts (cursor for miruro search); unknown query params and
// raw per_page spellings must not fragment the cache.
func searchCacheKey(name, q string, opts url.Values) string {
	page, perPage := provider.PageOpts(opts, 50)
	return name + "|" + titlematch.Norm(q) + "|" + strconv.Itoa(page) + "|" + strconv.Itoa(perPage) + "|" + opts.Get("cursor")
}

// maxSegmentBytes returns the configured HLS segment size cap.
func maxSegmentBytes() int64 {
	if v := os.Getenv("HLS_MAX_SEGMENT_BYTES"); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil && n > 0 {
			return n
		}
	}
	return defaultMaxSegmentBytes
}

// hlsClientRPS returns the configured per-client HLS request rate.
func hlsClientRPS() float64 {
	if v := os.Getenv("HLS_CLIENT_RPS"); v != "" {
		if f, err := strconv.ParseFloat(v, 64); err == nil && f > 0 && !math.IsInf(f, 0) && !math.IsNaN(f) {
			return f
		}
	}
	return defaultHLSClientRPS
}

// clientLimiter lazily initializes the per-client HLS limiter so zero-value
// test servers still limit.
func (s *server) clientLimiter() *httpx.Limiter {
	s.hlsLimiterOnce.Do(func() {
		if s.hlsLimiter == nil {
			s.hlsLimiter = httpx.NewLimiter(hlsClientRPS(), 0)
		}
	})
	return s.hlsLimiter
}

// hlsBlockedIP reports whether ip is a loopback, private, link-local,
// multicast, unspecified or otherwise reserved address that /api/hls must
// never fetch (cloud metadata lives in link-local 169.254.0.0/16).
func hlsBlockedIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	if ip4 := ip.To4(); ip4 != nil {
		if ip4.IsLoopback() || ip4.IsPrivate() || ip4.IsUnspecified() ||
			ip4.IsLinkLocalUnicast() || ip4.IsLinkLocalMulticast() ||
			ip4.IsMulticast() || ip4.IsInterfaceLocalMulticast() {
			return true
		}
		switch {
		case ip4[0] == 0, ip4[0] >= 240: // 0.0.0.0/8, 240.0.0.0/4, broadcast
			return true
		case ip4[0] == 100 && ip4[1] >= 64 && ip4[1] <= 127: // 100.64.0.0/10 CGNAT
			return true
		case ip4[0] == 192 && ip4[1] == 0 && (ip4[2] == 0 || ip4[2] == 2): // 192.0.0.0/24, 192.0.2.0/24
			return true
		case ip4[0] == 198 && (ip4[1] == 18 || ip4[1] == 19): // 198.18.0.0/15 benchmark
			return true
		case ip4[0] == 198 && ip4[1] == 51 && ip4[2] == 100: // 198.51.100.0/24
			return true
		case ip4[0] == 203 && ip4[1] == 0 && ip4[2] == 113: // 203.0.113.0/24
			return true
		}
		return false
	}
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsUnspecified() ||
		ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsMulticast() || ip.IsInterfaceLocalMulticast() {
		return true
	}
	if len(ip) == net.IPv6len {
		// IPv4-compatible (::/96), NAT64 (64:ff9b::/96), 6to4 (2002::/16),
		// Teredo (2001::/32) and documentation (2001:db8::/32) prefixes.
		if ip[0] == 0 && ip[1] == 0 && ip[2] == 0 && ip[3] == 0 &&
			ip[4] == 0 && ip[5] == 0 && ip[6] == 0 && ip[7] == 0 &&
			ip[8] == 0 && ip[9] == 0 && ip[10] == 0 && ip[11] == 0 {
			return true
		}
		if ip[0] == 0x00 && ip[1] == 0x64 && ip[2] == 0xff && ip[3] == 0x9b {
			return true
		}
		if ip[0] == 0x20 && ip[1] == 0x02 {
			return true
		}
		if ip[0] == 0x20 && ip[1] == 0x01 && ip[2] == 0x00 && ip[3] == 0x00 {
			return true
		}
		if ip[0] == 0x20 && ip[1] == 0x01 && ip[2] == 0x0d && ip[3] == 0xb8 {
			return true
		}
	}
	return false
}

// hlsHostExplicit reports whether host matches an explicit HLS_ALLOWED_HOSTS
// entry (operator opt-in, including for private/internal addresses).
func (s *server) hlsHostExplicit(host string) bool {
	if len(s.hlsAllowed) == 0 {
		return false
	}
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	for _, h := range s.hlsAllowed {
		if host == h || strings.HasSuffix(host, "."+h) {
			return true
		}
	}
	return false
}

// hlsResolveHost resolves host and returns the addresses to dial, refusing
// private/loopback/link-local/metadata/reserved IPs unless the host is
// explicitly allowlisted via HLS_ALLOWED_HOSTS.
func (s *server) hlsResolveHost(ctx context.Context, host string) ([]net.IP, error) {
	host = strings.TrimSuffix(strings.TrimSpace(host), ".")
	if host == "" {
		return nil, errors.New("empty host")
	}
	explicit := s.hlsHostExplicit(host)
	if ip := net.ParseIP(host); ip != nil {
		if !explicit && hlsBlockedIP(ip) {
			return nil, errHLSBlockedIP
		}
		return []net.IP{ip}, nil
	}
	addrs, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, err
	}
	if len(addrs) == 0 {
		return nil, errors.New("no addresses for host")
	}
	ips := make([]net.IP, 0, len(addrs))
	for _, a := range addrs {
		if !explicit && hlsBlockedIP(a.IP) {
			return nil, errHLSBlockedIP
		}
		ips = append(ips, a.IP)
	}
	return ips, nil
}

// hlsTransport builds the HLS transport with a dialer that validates every
// resolved IP before connecting (catching DNS rebinding and redirects).
func (s *server) hlsTransport() *http.Transport {
	tr := streamTransport.Clone()
	base := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, err
		}
		ips, err := s.hlsResolveHost(ctx, host)
		if err != nil {
			return nil, err
		}
		var lastErr error
		for _, ip := range ips {
			conn, derr := base.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
			if derr == nil {
				return conn, nil
			}
			lastErr = derr
		}
		if lastErr == nil {
			lastErr = errors.New("no addresses to dial")
		}
		return nil, lastErr
	}
	return tr
}

// hlsHTTPClient returns the client for HLS playback fetches. Redirects are
// re-checked against the host allowlist and the private-IP guard: it only
// guards the URL we were asked for, and the default policy would happily
// follow a hop to any host.
func (s *server) hlsHTTPClient() *http.Client {
	s.hlsClientOnce.Do(func() {
		s.hlsClient = &http.Client{
			Transport: s.hlsTransport(),
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				if len(via) >= 10 {
					return errors.New("stopped after 10 redirects")
				}
				if !s.hlsHostAllowed(req.URL.Hostname()) {
					return errors.New("redirect to a host not allowed by HLS_ALLOWED_HOSTS")
				}
				if _, err := s.hlsResolveHost(req.Context(), req.URL.Hostname()); err != nil {
					return errors.New("redirect to a private or reserved address is not allowed")
				}
				return nil
			},
		}
	})
	return s.hlsClient
}

// clientIP returns the requester's address with any port stripped, for
// per-client rate limiting. Falls back to the raw RemoteAddr if it has no
// port (e.g. already just a host, or a malformed address).
//
// With HLS_TRUST_PROXY=1 the leftmost X-Forwarded-For entry wins when the
// socket peer is a loopback/private address (the operator's reverse proxy):
// behind a reverse proxy every request shares the proxy's address, which
// would collapse the per-client throttle into one global bucket. A direct
// client on a public address cannot spoof the header.
func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	if os.Getenv("HLS_TRUST_PROXY") == "1" && trustedProxyPeer(host) {
		if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
			if first := strings.TrimSpace(strings.Split(xff, ",")[0]); net.ParseIP(first) != nil {
				return first
			}
		}
	}
	return host
}

// trustedProxyPeer reports whether host is a loopback or private address, i.e.
// plausibly an operator-controlled reverse proxy.
func trustedProxyPeer(host string) bool {
	ip := net.ParseIP(strings.TrimSpace(host))
	if ip == nil {
		return false
	}
	return ip.IsLoopback() || ip.IsPrivate()
}

// searchPages lazily initializes the search/catalog cache so zero-value test
// servers still cache.
func (s *server) searchPages() *cache.Cache[provider.SearchPage] {
	s.searchOnce.Do(func() {
		if s.searchCache == nil {
			s.searchCache = cache.New[provider.SearchPage](500, searchCacheTTL)
		}
	})
	return s.searchCache
}

// episodeLists lazily initializes the episode cache so zero-value test servers
// still cache.
func (s *server) episodeLists() *cache.Cache[[]provider.Episode] {
	s.episodeOnce.Do(func() {
		if s.episodeCache == nil {
			s.episodeCache = cache.New[[]provider.Episode](500, episodeCacheTTL)
		}
	})
	return s.episodeCache
}

// episodeThumbs lazily initializes the AniList thumbnail cache so
// zero-value test servers still enrich.
func (s *server) episodeThumbs() *cache.Cache[map[int]string] {
	s.thumbOnce.Do(func() {
		if s.thumbCache == nil {
			s.thumbCache = cache.New[map[int]string](500, episodeCacheTTL)
		}
	})
	return s.thumbCache
}

// enrichThumbnails fills Episode.Image from AniList per-episode thumbnails,
// matched by title (episode numbers align within a confident title match).
// Streaming providers have no thumbnail source of their own, so AniList is
// the unified source for all of them; anilist responses already carry
// images. Lookup failures are silent and cached too — thumbnails are
// cosmetic and must never fail the episode list.
func (s *server) enrichThumbnails(ctx context.Context, eps []provider.Episode, title string) {
	key := titlematch.Norm(title)
	if key == "" || len(eps) == 0 {
		return
	}
	imgs, ok := s.episodeThumbs().Get(key)
	if !ok {
		imgs = s.fetchThumbnails(ctx, title)
		s.episodeThumbs().Put(key, imgs)
	}
	for i := range eps {
		if eps[i].Image == "" {
			eps[i].Image = imgs[eps[i].Number]
		}
	}
}

// fetchThumbnails resolves title → AniList media → episode number → image.
// Only strict/canonical matches (MatchScore >= 50) qualify: the 45-point
// prefix tier is reserved for miruro's playback fallback, so a sequel cannot
// inherit the original's episode images.
func (s *server) fetchThumbnails(ctx context.Context, title string) map[int]string {
	none := map[int]string{}
	al, ok := s.providers["anilist"]
	if !ok {
		return none
	}
	page, err := al.Search(ctx, title, nil)
	if err != nil {
		return none
	}
	bestID, best := "", 0
	for _, r := range page.Results {
		sc := titlematch.MatchScore(title, r.Titles()...)
		if sc > best {
			best, bestID = sc, r.ID
		}
	}
	if best < 50 {
		return none
	}
	eps, err := al.Episodes(ctx, bestID, nil)
	if err != nil {
		return none
	}
	imgs := make(map[int]string, len(eps))
	for _, ep := range eps {
		if ep.Image != "" {
			imgs[ep.Number] = ep.Image
		}
	}
	return imgs
}

// cachedSearch wraps a provider's Search with a 10-minute in-memory cache.
// Only successful pages are cached. Concurrent identical misses (same name,
// q, opts) are coalesced via searchFlight into a single upstream call.
func (s *server) cachedSearch(ctx context.Context, name string, p provider.Provider, q string, opts url.Values) (provider.SearchPage, error) {
	key := searchCacheKey(name, q, opts)
	if page, ok := s.searchPages().Get(key); ok {
		return page, nil
	}
	return s.searchFlight.Do(key, func() (provider.SearchPage, error) {
		page, err := p.Search(ctx, q, opts)
		if err != nil {
			return provider.SearchPage{}, err
		}
		s.searchPages().Put(key, page)
		return page, nil
	})
}

// cachedEpisodes wraps a provider's Episodes with a 10-minute in-memory
// cache. Only successful, non-empty lists are cached. Concurrent identical
// misses are coalesced via episodeFlight into a single upstream call; each
// caller still gets its own copy of the slice so none can mutate another's.
func (s *server) cachedEpisodes(ctx context.Context, name string, p provider.Provider, id string, opts url.Values) ([]provider.Episode, error) {
	// Only provider-relevant opts belong in the key: ?title= drives thumbnail
	// enrichment and arbitrary junk params must not fragment/evict the cache.
	key := name + "|" + id + "|" + opts.Get("slug")
	if eps, ok := s.episodeLists().Get(key); ok {
		out := make([]provider.Episode, len(eps))
		copy(out, eps)
		return out, nil
	}
	eps, err := s.episodeFlight.Do(key, func() ([]provider.Episode, error) {
		eps, err := p.Episodes(ctx, id, opts)
		if err != nil {
			return nil, err
		}
		if len(eps) > 0 {
			cp := make([]provider.Episode, len(eps))
			copy(cp, eps)
			s.episodeLists().Put(key, cp)
		}
		return eps, nil
	})
	if err != nil {
		return nil, err
	}
	out := make([]provider.Episode, len(eps))
	copy(out, eps)
	return out, nil
}

func parseAllowedHosts() []string {
	raw := strings.TrimSpace(os.Getenv("HLS_ALLOWED_HOSTS"))
	if raw == "" {
		return nil
	}
	var out []string
	for _, part := range strings.Split(raw, ",") {
		if h := strings.ToLower(strings.TrimSpace(part)); h != "" {
			out = append(out, h)
		}
	}
	return out
}

func (s *server) hlsHostAllowed(host string) bool {
	return len(s.hlsAllowed) == 0 || s.hlsHostExplicit(host)
}

// Options configures NewWithOptions.
type Options struct {
	// DisableWarmup skips the background catalog prewarm loop (tests).
	DisableWarmup bool
	// Context cancels the background warmup loop when done (default Background).
	Context context.Context
}

// New returns the gateway handler with background catalog prewarm enabled.
func New() http.Handler { return NewWithOptions(Options{}) }

// NewWithOptions returns the gateway handler with the given options.
func NewWithOptions(o Options) http.Handler {
	s := &server{
		providers: map[string]provider.Provider{
			"aniwatch": aniwatch.NewProvider(),
			"aniyan":   aniyan.NewProvider(),
			"anilist":  anilist.NewProvider(),
			"jikan":    jikan.NewProvider(),
			"miruro":   miruro.NewProvider(),
			"reanime":  reanime.NewProvider(),
		},
		hlsAllowed:   parseAllowedHosts(),
		searchCache:  cache.New[provider.SearchPage](500, searchCacheTTL),
		episodeCache: cache.New[[]provider.Episode](500, episodeCacheTTL),
	}
	if !o.DisableWarmup {
		ctx := o.Context
		if ctx == nil {
			ctx = context.Background()
		}
		go s.warmCatalogsLoop(ctx)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/", func(w http.ResponseWriter, _ *http.Request) {
		writeErr(w, http.StatusNotFound, "not found")
	})
	mux.HandleFunc("GET /", handleIndex)
	mux.HandleFunc("GET /api/providers", s.handleProviders)
	mux.HandleFunc("GET /api/search", s.handleUnifiedSearch)
	mux.HandleFunc("GET /api/catalog", s.handleUnifiedCatalog)
	mux.HandleFunc("GET /api/match", s.handleUnifiedMatch)

	// Normalized, provider-selected surface.
	mux.HandleFunc("GET /api/{provider}/search", s.handleSearch)
	mux.HandleFunc("GET /api/{provider}/catalog", s.handleProviderCatalog)
	mux.HandleFunc("GET /api/{provider}/episodes/{id}", s.handleEpisodes)
	mux.HandleFunc("GET /api/{provider}/servers/{id}", s.handleServers)
	mux.HandleFunc("GET /api/{provider}/stream", s.handleStream)

	mux.HandleFunc("GET /api/hls", s.handleHLS)

	// Per-viewer state (history/progress/prefs) lives server-side.
	mux.HandleFunc("GET /api/user", s.handleUserGet)
	mux.HandleFunc("POST /api/user", s.handleUserPost)
	mux.HandleFunc("DELETE /api/user", s.handleUserDelete)
	return withCORS(withRecover(mux))
}

// responseTracker records whether a handler has started writing a response so
// withRecover does not append a second status/body after a late panic.
type responseTracker struct {
	http.ResponseWriter
	wroteHeader bool
}

func (t *responseTracker) WriteHeader(code int) {
	t.wroteHeader = true
	t.ResponseWriter.WriteHeader(code)
}

func (t *responseTracker) Write(b []byte) (int, error) {
	t.wroteHeader = true
	return t.ResponseWriter.Write(b)
}

func (t *responseTracker) Unwrap() http.ResponseWriter { return t.ResponseWriter }

func (t *responseTracker) Flush() {
	if f, ok := t.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// withRecover turns a handler panic into a JSON 500 instead of a dropped
// connection, and logs it with a stack trace once.
func withRecover(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tw := &responseTracker{ResponseWriter: w}
		defer func() {
			if rec := recover(); rec != nil {
				log.Printf("panic in %s %s: %v\n%s", r.Method, r.URL.Path, rec, debug.Stack())
				if !tw.wroteHeader {
					writeErr(tw, http.StatusInternalServerError, "internal server error")
				}
			}
		}()
		next.ServeHTTP(tw, r)
	})
}

var (
	indexOnce sync.Once
	indexHTML []byte
)

// indexPage returns the embedded SPA shell, read once at first use.
func indexPage() []byte {
	indexOnce.Do(func() {
		indexHTML, _ = webDist.ReadFile("web/dist/index.html")
	})
	return indexHTML
}

// serveEmbeddedFile streams one embedded file from web/dist.
func serveEmbeddedFile(w http.ResponseWriter, r *http.Request, name, cacheControl string) {
	f, err := webDist.Open("web/dist/" + name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.IsDir() {
		http.NotFound(w, r)
		return
	}
	if cacheControl != "" {
		w.Header().Set("Cache-Control", cacheControl)
	}
	rs, ok := f.(io.ReadSeeker)
	if !ok {
		data, rerr := io.ReadAll(f)
		if rerr != nil {
			http.NotFound(w, r)
			return
		}
		rs = bytes.NewReader(data)
	}
	http.ServeContent(w, r, name, time.Time{}, rs)
}

// handleIndex serves the built Vite SPA (embedded from web/dist) and falls
// back to index.html so client-side routes work on refresh.
func handleIndex(w http.ResponseWriter, r *http.Request) {
	p := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
	if p == "" {
		p = "index.html"
	}
	if strings.HasPrefix(p, "assets/") {
		serveEmbeddedFile(w, r, p, "public, max-age=31536000, immutable")
		return
	}
	if p != "index.html" {
		if f, err := webDist.Open("web/dist/" + p); err == nil {
			st, serr := f.Stat()
			_ = f.Close()
			if serr == nil {
				if st.IsDir() {
					http.NotFound(w, r)
					return
				}
				cc := ""
				if strings.HasSuffix(p, ".html") {
					cc = "no-cache"
				}
				serveEmbeddedFile(w, r, p, cc)
				return
			}
		}
	}
	data := indexPage()
	if len(data) == 0 {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	http.ServeContent(w, r, "index.html", time.Time{}, bytes.NewReader(data))
}

// contentSecurityPolicy keeps scripts same-origin while allowing the external
// fonts, images, media, embed iframes and blob workers the SPA/player use.
const contentSecurityPolicy = "default-src 'self'; script-src 'self'; " +
	"style-src 'self' 'unsafe-inline' https://fonts.googleapis.com; " +
	"font-src 'self' data: https://fonts.gstatic.com; " +
	"img-src 'self' data: blob: https: http:; " +
	"media-src 'self' blob: https: http:; " +
	"connect-src 'self' https://fonts.googleapis.com https://fonts.gstatic.com; " +
	"frame-src https: http:; worker-src 'self' blob:; " +
	"object-src 'none'; base-uri 'self'; form-action 'self'"

func withCORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Range, Content-Type")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Security-Policy", contentSecurityPolicy)
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func (s *server) providerFor(w http.ResponseWriter, r *http.Request) (string, provider.Provider, bool) {
	name := strings.ToLower(r.PathValue("provider"))
	p, ok := s.providers[name]
	if !ok {
		writeErr(w, http.StatusNotFound, "unknown provider "+name+"; available: "+strings.Join(s.providerNames(), ", "))
		return "", nil, false
	}
	return name, p, true
}

func (s *server) providerNames() []string {
	names := make([]string, 0, len(s.providers))
	for n := range s.providers {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

func (s *server) handleProviders(w http.ResponseWriter, _ *http.Request) {
	names := s.providerNames()
	out := make([]provider.Info, 0, len(names))
	for _, n := range names {
		out = append(out, s.providers[n].Info())
	}
	writeJSON(w, http.StatusOK, map[string]any{"providers": out})
}

func (s *server) handleSearch(w http.ResponseWriter, r *http.Request) {
	name, p, ok := s.providerFor(w, r)
	if !ok {
		return
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" {
		writeErr(w, http.StatusBadRequest, "q is required")
		return
	}
	if len(q) > 200 {
		writeErr(w, http.StatusBadRequest, "q is too long (max 200 chars)")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), providerRequestTimeout)
	defer cancel()
	page, err := s.cachedSearch(ctx, name, p, q, r.URL.Query())
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"provider":   name,
		"query":      q,
		"results":    page.Results,
		"page":       page.Page,
		"perPage":    page.PerPage,
		"hasMore":    page.HasMore,
		"total":      page.Total,
		"totalPages": page.TotalPages,
		"nextCursor": page.NextCursor,
	})
}

type unifiedResult struct {
	Title           string                           `json:"title"`
	NormalizedTitle string                           `json:"normalizedTitle"`
	Image           string                           `json:"image,omitempty"`
	Format          string                           `json:"format,omitempty"`
	Status          string                           `json:"status,omitempty"`
	Year            int                              `json:"year,omitempty"`
	Episodes        int                              `json:"episodes,omitempty"`
	Description     string                           `json:"description,omitempty"`
	Genres          []string                         `json:"genres,omitempty"`
	Providers       map[string]provider.SearchResult `json:"providers"`

	score    int      // internal ranking for catalog results
	aliases  []string // every known title/alias for the group
	fromMeta bool     // metadata fields came from a metadata provider
}

// selectProviders returns provider names in stable order, optionally filtered
// by the comma-separated providers query parameter.
func (s *server) selectProviders(raw string) []string {
	names := s.providerNames()
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return names
	}
	want := map[string]bool{}
	for _, n := range strings.Split(raw, ",") {
		want[strings.ToLower(strings.TrimSpace(n))] = true
	}
	filtered := make([]string, 0, len(names))
	for _, n := range names {
		if want[n] {
			filtered = append(filtered, n)
		}
	}
	return filtered
}

// fetchPages runs one provider call per name in parallel and returns pages +
// per-provider error strings.
func (s *server) fetchPages(ctx context.Context, names []string, call func(ctx context.Context, name string, p provider.Provider) (provider.SearchPage, error)) (map[string]provider.SearchPage, map[string]string, bool) {
	type outcome struct {
		name string
		page provider.SearchPage
		err  error
	}
	ch := make(chan outcome, len(names))
	for _, n := range names {
		p := s.providers[n]
		go func(name string, p provider.Provider) {
			// Recover per goroutine: withRecover only covers the request's own
			// goroutine, so an unrecovered panic here would kill the process.
			defer func() {
				if rec := recover(); rec != nil {
					ch <- outcome{name: name, err: fmt.Errorf("panic: %v", rec)}
				}
			}()
			pg, err := call(ctx, name, p)
			ch <- outcome{name: name, page: pg, err: err}
		}(n, p)
	}
	pages := make(map[string]provider.SearchPage, len(names))
	errs := map[string]string{}
	hasMore := false
	pending := make(map[string]bool, len(names))
	for _, n := range names {
		pending[n] = true
	}
	for len(pending) > 0 {
		select {
		case o := <-ch:
			delete(pending, o.name)
			if o.err != nil {
				errs[o.name] = o.err.Error()
				continue
			}
			pages[o.name] = o.page
			if o.page.HasMore {
				hasMore = true
			}
		case <-ctx.Done():
			// A provider can block past the deadline when it shares an
			// in-flight call with another request (cache.Group waits for the
			// initiating context); return partial results instead of hanging.
			for n := range pending {
				errs[n] = ctx.Err().Error()
			}
			return pages, errs, hasMore
		}
	}
	return pages, errs, hasMore
}

type unifiedEntry struct {
	name  string
	idx   int
	total int
	r     provider.SearchResult
	meta  bool
}

// buildUnified groups provider results by canonical title. q is the search
// query (empty for catalog requests); catalog results rank by provider
// coverage and list position instead of query relevance.
func buildUnified(q string, names []string, pages map[string]provider.SearchPage) []*unifiedResult {
	return buildUnifiedWith(q, names, pages, nil)
}

// buildUnified is the server-aware variant: it knows which providers are
// metadata-only and prefers their richer fields when groups merge.
func (s *server) buildUnified(q string, names []string, pages map[string]provider.SearchPage) []*unifiedResult {
	return buildUnifiedWith(q, names, pages, s.isDataProvider)
}

// buildUnifiedWith flattens provider pages and unions entries that share a
// canonical key, an alias key, or a plural-insensitive loose key. Listings
// that use different title variants (English vs romaji, "Titan" vs "Titans",
// provider qualifiers) land in one row, with metadata-provider fields
// preferred for the merged card.
func buildUnifiedWith(q string, names []string, pages map[string]provider.SearchPage, isMeta func(string) bool) []*unifiedResult {
	var entries []unifiedEntry
	for _, name := range names {
		pg, ok := pages[name]
		if !ok {
			continue
		}
		meta := isMeta != nil && isMeta(name)
		for idx, r := range pg.Results {
			if len(r.Titles()) == 0 && strings.TrimSpace(r.ID) == "" {
				continue
			}
			entries = append(entries, unifiedEntry{name: name, idx: idx, total: len(pg.Results), r: r, meta: meta})
		}
	}
	if len(entries) == 0 {
		return nil
	}
	parent := make([]int, len(entries))
	for i := range parent {
		parent[i] = i
	}
	var find func(int) int
	find = func(x int) int {
		for parent[x] != x {
			parent[x] = parent[parent[x]]
			x = parent[x]
		}
		return x
	}
	union := func(a, b int) {
		ra, rb := find(a), find(b)
		if ra == rb {
			return
		}
		if ra < rb {
			parent[rb] = ra
		} else {
			parent[ra] = rb
		}
	}
	keyOwner := map[string]int{}
	looseOwner := map[string]int{}
	for i, e := range entries {
		titles := e.r.Titles()
		if len(titles) == 0 {
			titles = []string{strings.TrimSpace(e.r.ID)}
		}
		for _, t := range titles {
			if key := titlematch.GroupKey(t); key != "" {
				if owner, ok := keyOwner[key]; ok {
					union(i, owner)
				} else {
					keyOwner[key] = i
				}
			}
			if loose := titlematch.LooseKey(t); loose != "" {
				if owner, ok := looseOwner[loose]; ok {
					union(i, owner)
				} else {
					looseOwner[loose] = i
				}
			}
		}
	}
	type component struct {
		entries []unifiedEntry
	}
	compIndex := map[int]int{}
	var comps []*component
	for i, e := range entries {
		root := find(i)
		if ci, ok := compIndex[root]; ok {
			comps[ci].entries = append(comps[ci].entries, e)
		} else {
			compIndex[root] = len(comps)
			comps = append(comps, &component{entries: []unifiedEntry{e}})
		}
	}
	results := make([]*unifiedResult, 0, len(comps))
	for _, comp := range comps {
		g := &unifiedResult{Providers: map[string]provider.SearchResult{}}
		seenAlias := map[string]bool{}
		addAlias := func(t string) {
			t = strings.TrimSpace(t)
			if t == "" {
				return
			}
			key := strings.ToLower(t)
			if seenAlias[key] {
				return
			}
			seenAlias[key] = true
			g.aliases = append(g.aliases, t)
		}
		titleRank := 0
		titleFromMeta := false
		for _, e := range comp.entries {
			titles := e.r.Titles()
			rank := 0
			if q != "" {
				rank = titlematch.RankAny(q, titles...)
			}
			if e.r.Title != "" {
				replaceTitle := g.Title == ""
				if !replaceTitle {
					if q != "" {
						if rank > titleRank || (rank == titleRank && e.meta && !titleFromMeta) {
							replaceTitle = true
						}
					} else if e.meta && !titleFromMeta {
						replaceTitle = true
					}
				}
				if replaceTitle {
					g.Title = e.r.Title
					titleRank = rank
					titleFromMeta = e.meta
				}
			}
			canReplace := func(empty bool) bool {
				return empty || (e.meta && !g.fromMeta)
			}
			if e.r.Image != "" && canReplace(g.Image == "") {
				g.Image = e.r.Image
			}
			if e.r.Format != "" && canReplace(g.Format == "") {
				g.Format = e.r.Format
			}
			if e.r.Status != "" && canReplace(g.Status == "") {
				g.Status = e.r.Status
			}
			if e.r.Year != 0 && canReplace(g.Year == 0) {
				g.Year = e.r.Year
			}
			if e.r.Episodes != 0 && canReplace(g.Episodes == 0) {
				g.Episodes = e.r.Episodes
			}
			if e.r.Description != "" && canReplace(g.Description == "") {
				g.Description = e.r.Description
			}
			if len(e.r.Genres) > 0 && canReplace(len(g.Genres) == 0) {
				g.Genres = append([]string(nil), e.r.Genres...)
			}
			if e.meta {
				g.fromMeta = true
			}
			for _, t := range titles {
				addAlias(t)
			}
			if _, dup := g.Providers[e.name]; !dup {
				g.Providers[e.name] = e.r
			}
			g.score += e.total - e.idx
		}
		if g.Title == "" && len(g.aliases) > 0 {
			g.Title = g.aliases[0]
		}
		if g.Title == "" {
			for _, r := range g.Providers {
				if r.Title != "" {
					g.Title = r.Title
					break
				}
			}
		}
		key := titlematch.GroupKey(g.Title)
		if key == "" {
			for _, r := range g.Providers {
				if id := strings.ToLower(strings.TrimSpace(r.ID)); id != "" {
					key = id
					break
				}
			}
		}
		if key == "" {
			continue
		}
		g.NormalizedTitle = key
		results = append(results, g)
	}
	sort.SliceStable(results, func(i, j int) bool {
		if q != "" {
			ri := titlematch.RankAny(q, results[i].aliases...)
			rj := titlematch.RankAny(q, results[j].aliases...)
			if ri != rj {
				return ri > rj
			}
		} else if results[i].score != results[j].score {
			return results[i].score > results[j].score
		}
		if len(results[i].Providers) != len(results[j].Providers) {
			return len(results[i].Providers) > len(results[j].Providers)
		}
		return results[i].Title < results[j].Title
	})
	return results
}

// catalogSections are the home rows requested by the frontend
// (web/src/pages/Home.tsx).
var catalogSections = []string{"trending", "popular", "latest", "new", "upcoming", "top"}

func catalogCacheKey(name, section string, opts url.Values) string {
	page, perPage := provider.PageOpts(opts, 50)
	return "catalog|" + name + "|" + strings.ToLower(section) + "|" + strconv.Itoa(page) + "|" + strconv.Itoa(perPage)
}

// warmCatalogs refreshes every provider's first catalog page for the home
// rows and writes it straight into the cache, so the UI stays fast even when
// the 10-minute TTLs roll over.
func (s *server) warmCatalogs(ctx context.Context) {
	if ctx.Err() != nil {
		return
	}
	// Matches the frontend's first catalog page (PER_PAGE in useCatalog.ts).
	opts := url.Values{"page": {"1"}, "per_page": {"18"}}
	var wg sync.WaitGroup
	for _, name := range s.providerNames() {
		p := s.providers[name]
		for _, section := range catalogSections {
			wg.Add(1)
			go func(name string, p provider.Provider, section string) {
				defer wg.Done()
				page, err := p.Catalog(ctx, section, opts)
				if err != nil {
					return
				}
				s.searchPages().Put(catalogCacheKey(name, section, opts), page)
			}(name, p, section)
		}
	}
	wg.Wait()
}

// warmCatalogsLoop pre-fills the catalog caches on startup and refreshes them
// every 5 minutes (half the cache TTL), stopping when ctx is cancelled.
func (s *server) warmCatalogsLoop(ctx context.Context) {
	ticker := time.NewTicker(5 * time.Minute)
	defer ticker.Stop()
	for {
		if ctx.Err() != nil {
			return
		}
		runCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
		s.warmCatalogs(runCtx)
		cancel()
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *server) cachedCatalog(ctx context.Context, name string, p provider.Provider, section string, opts url.Values) (provider.SearchPage, error) {
	key := catalogCacheKey(name, section, opts)
	if page, ok := s.searchPages().Get(key); ok {
		return page, nil
	}
	// Shares searchFlight with cachedSearch: their keys never collide (this
	// one is always "catalog|"-prefixed), and coalescing a stampede here is
	// the same fix for the same cache.
	return s.searchFlight.Do(key, func() (provider.SearchPage, error) {
		page, err := p.Catalog(ctx, section, opts)
		if err != nil {
			return provider.SearchPage{}, err
		}
		s.searchPages().Put(key, page)
		return page, nil
	})
}

// handleUnifiedSearch queries every provider in parallel and groups results
// that normalize to the same title, so one row shows which providers have it.
func (s *server) handleUnifiedSearch(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" {
		writeErr(w, http.StatusBadRequest, "q is required")
		return
	}
	if len(q) > 200 {
		writeErr(w, http.StatusBadRequest, "q is too long (max 200 chars)")
		return
	}
	opts := r.URL.Query()
	page, perPage := provider.PageOpts(opts, 50)
	names := s.selectProviders(opts.Get("providers"))
	if len(names) == 0 {
		writeErr(w, http.StatusBadRequest, "no known providers selected")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	fetchCtx, fetchCancel := context.WithTimeout(ctx, 20*time.Second)
	pages, errs, hasMore := s.fetchPages(fetchCtx, names, func(ctx context.Context, name string, p provider.Provider) (provider.SearchPage, error) {
		return s.cachedSearch(ctx, name, p, q, opts)
	})
	fetchCancel()
	pages = s.expandUnifiedPages(ctx, q, names, pages, opts)
	for name := range pages {
		delete(errs, name)
	}
	for _, pg := range pages {
		if pg.HasMore {
			hasMore = true
			break
		}
	}
	resp := map[string]any{
		"query":   q,
		"page":    page,
		"perPage": perPage,
		"results": s.buildUnified(q, names, pages),
		"hasMore": hasMore,
	}
	if len(errs) > 0 {
		resp["errors"] = errs
	}
	writeJSON(w, http.StatusOK, resp)
}

// handleUnifiedCatalog aggregates a catalog section (trending, popular,
// latest, upcoming) across providers, grouped by normalized title.
func (s *server) handleUnifiedCatalog(w http.ResponseWriter, r *http.Request) {
	opts := r.URL.Query()
	section := strings.ToLower(strings.TrimSpace(opts.Get("section")))
	if section == "" {
		section = "trending"
	}
	page, perPage := provider.PageOpts(opts, 50)
	names := s.selectProviders(opts.Get("providers"))
	if len(names) == 0 {
		writeErr(w, http.StatusBadRequest, "no known providers selected")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	pages, errs, hasMore := s.fetchPages(ctx, names, func(ctx context.Context, name string, p provider.Provider) (provider.SearchPage, error) {
		return s.cachedCatalog(ctx, name, p, section, opts)
	})
	resp := map[string]any{
		"section": section,
		"page":    page,
		"perPage": perPage,
		"results": s.buildUnified("", names, pages),
		"hasMore": hasMore,
	}
	if len(errs) > 0 {
		resp["errors"] = errs
	}
	writeJSON(w, http.StatusOK, resp)
}

// isDataProvider reports whether name is metadata-only (no playable streams).
func (s *server) isDataProvider(name string) bool {
	p, ok := s.providers[name]
	if !ok {
		return false
	}
	for _, c := range p.Info().Capabilities {
		if c == "metadata" {
			return true
		}
	}
	return false
}

const (
	maxExpansionTargets = 3
	maxExpansionQueries = 3
)

// searchExpansionPlan holds alternate queries derived from matching provider
// results plus every known title variant of the target work.
type searchExpansionPlan struct {
	queries []string
	targets []string
}

// searchExpansions derives alternate search queries and known title variants
// from provider results that already match q (metadata aliases, romaji/English
// titles, synonyms). Providers that index a different title variant can then
// be searched too.
func searchExpansions(q string, names []string, pages map[string]provider.SearchPage, isMeta func(string) bool) searchExpansionPlan {
	type candidate struct {
		score int
		order int
		idx   int
		r     provider.SearchResult
	}
	var cands []candidate
	for order, name := range names {
		pg, ok := pages[name]
		if !ok {
			continue
		}
		meta := isMeta != nil && isMeta(name)
		for idx, r := range pg.Results {
			if !meta && len(r.Aliases) == 0 {
				continue
			}
			sc := titlematch.MatchScore(q, r.Titles()...)
			if sc < 40 {
				continue
			}
			cands = append(cands, candidate{score: sc, order: order, idx: idx, r: r})
		}
	}
	sort.SliceStable(cands, func(i, j int) bool {
		if cands[i].score != cands[j].score {
			return cands[i].score > cands[j].score
		}
		if cands[i].order != cands[j].order {
			return cands[i].order < cands[j].order
		}
		return cands[i].idx < cands[j].idx
	})
	qKey, qLoose := titlematch.GroupKey(q), titlematch.LooseKey(q)
	seenQuery := map[string]bool{titlematch.Norm(q): true}
	seenTarget := map[string]bool{}
	seenTitle := map[string]bool{}
	var plan searchExpansionPlan
	addTarget := func(t string) {
		t = strings.TrimSpace(t)
		if t == "" {
			return
		}
		key := strings.ToLower(t)
		if seenTitle[key] {
			return
		}
		seenTitle[key] = true
		plan.targets = append(plan.targets, t)
	}
	addQuery := func(t string) {
		if len(plan.queries) >= maxExpansionQueries {
			return
		}
		t = strings.TrimSpace(t)
		if t == "" || len(t) > 200 {
			return
		}
		norm := titlematch.Norm(t)
		if norm == "" || seenQuery[norm] {
			return
		}
		if key := titlematch.GroupKey(t); key != "" && key == qKey {
			return
		}
		if loose := titlematch.LooseKey(t); loose != "" && loose == qLoose {
			return
		}
		seenQuery[norm] = true
		plan.queries = append(plan.queries, t)
	}
	works := 0
	for _, c := range cands {
		if works >= maxExpansionTargets {
			break
		}
		key := titlematch.LooseKey(c.r.Title)
		if key == "" {
			key = titlematch.GroupKey(c.r.Title)
		}
		if key == "" {
			key = strings.ToLower(strings.TrimSpace(c.r.ID))
		}
		if seenTarget[key] {
			continue
		}
		seenTarget[key] = true
		works++
		for _, t := range c.r.Titles() {
			addTarget(t)
		}
		addQuery(c.r.Title)
		for _, a := range c.r.Aliases {
			addQuery(a)
		}
	}
	return plan
}

// pageMatchesAny reports whether page carries a result strongly matching any
// of targets (canonical/loose title match or strict Score >= 50).
func pageMatchesAny(pg provider.SearchPage, targets []string) bool {
	for _, r := range pg.Results {
		titles := r.Titles()
		for _, target := range targets {
			if titlematch.MatchScore(target, titles...) >= 50 {
				return true
			}
		}
	}
	return false
}

// expandUnifiedPages searches streaming providers that found no match for q
// (or any known alias of the target work) with alternate metadata-derived
// queries, merging any new results into their pages.
func (s *server) expandUnifiedPages(ctx context.Context, q string, names []string, pages map[string]provider.SearchPage, opts url.Values) map[string]provider.SearchPage {
	if q == "" || len(pages) == 0 {
		return pages
	}
	plan := searchExpansions(q, names, pages, s.isDataProvider)
	if len(plan.queries) == 0 {
		return pages
	}
	targets := append([]string{q}, plan.targets...)
	var need []string
	for _, name := range names {
		if s.isDataProvider(name) {
			continue
		}
		if pg, ok := pages[name]; ok && pageMatchesAny(pg, targets) {
			continue
		}
		need = append(need, name)
	}
	if len(need) == 0 {
		return pages
	}
	type outcome struct {
		name string
		page provider.SearchPage
		ok   bool
	}
	ch := make(chan outcome, len(need))
	for _, name := range need {
		p := s.providers[name]
		go func(name string, p provider.Provider) {
			defer func() {
				if rec := recover(); rec != nil {
					ch <- outcome{name: name}
				}
			}()
			for _, query := range plan.queries {
				pg, err := s.cachedSearch(ctx, name, p, query, opts)
				if err != nil || len(pg.Results) == 0 || !pageMatchesAny(pg, targets) {
					continue
				}
				ch <- outcome{name: name, page: pg, ok: true}
				return
			}
			ch <- outcome{name: name}
		}(name, p)
	}
	for remaining := len(need); remaining > 0; remaining-- {
		select {
		case o := <-ch:
			if !o.ok {
				continue
			}
			existing, ok := pages[o.name]
			if !ok {
				pages[o.name] = o.page
				continue
			}
			merged := existing
			merged.Results = append([]provider.SearchResult(nil), existing.Results...)
			seen := map[string]bool{}
			for _, r := range existing.Results {
				seen[resultKey(r)] = true
			}
			for _, r := range o.page.Results {
				key := resultKey(r)
				if seen[key] {
					continue
				}
				seen[key] = true
				merged.Results = append(merged.Results, r)
			}
			merged.HasMore = existing.HasMore || o.page.HasMore
			pages[o.name] = merged
		case <-ctx.Done():
			return pages
		}
	}
	return pages
}

func resultKey(r provider.SearchResult) string {
	if id := strings.TrimSpace(r.ID); id != "" {
		return "id:" + id
	}
	return "t:" + strings.ToLower(strings.TrimSpace(r.Title))
}

// titleMatchScore scores query against a unified group's title, aliases and
// provider listings. Canonical (or loose plural) equality wins, then strict
// Score; the 45-point prefix tier is reserved for miruro's playback fallback
// and must not auto-resolve a sequel here.
func titleMatchScore(query string, r *unifiedResult) int {
	candidates := make([]string, 0, 1+len(r.aliases)+2*len(r.Providers))
	candidates = append(candidates, r.Title)
	candidates = append(candidates, r.aliases...)
	for _, p := range r.Providers {
		candidates = append(candidates, p.Titles()...)
	}
	return titlematch.MatchScore(query, candidates...)
}

// findUnifiedMatch picks the best group for title from unified results.
// Groups carrying a playable provider win ties over metadata-only groups.
func (s *server) findUnifiedMatch(title string, results []*unifiedResult) *unifiedResult {
	hasStream := func(r *unifiedResult) bool {
		for name := range r.Providers {
			if !s.isDataProvider(name) {
				return true
			}
		}
		return false
	}
	var best *unifiedResult
	bestScore := 0
	for _, r := range results {
		sc := titleMatchScore(title, r)
		if sc < 50 {
			continue
		}
		if best == nil || sc > bestScore ||
			(sc == bestScore && hasStream(r) && !hasStream(best)) ||
			(sc == bestScore && hasStream(r) == hasStream(best) && len(r.Providers) > len(best.Providers)) {
			best, bestScore = r, sc
		}
	}
	return best
}

// handleUnifiedMatch searches every provider and returns the single best
// unified group for title (or null), preferring groups that carry a streaming
// provider. Detail pages use it to resolve a metadata-provider title to every
// playable source in one backend call.
func (s *server) handleUnifiedMatch(w http.ResponseWriter, r *http.Request) {
	title := strings.TrimSpace(r.URL.Query().Get("title"))
	if title == "" {
		writeErr(w, http.StatusBadRequest, "title is required")
		return
	}
	if len(title) > 200 {
		writeErr(w, http.StatusBadRequest, "title is too long (max 200 chars)")
		return
	}
	opts := r.URL.Query()
	matchOpts := make(url.Values, len(opts)+2)
	for k, vs := range opts {
		matchOpts[k] = vs
	}
	matchOpts.Set("page", "1")
	matchOpts.Set("per_page", "50")
	names := s.selectProviders(opts.Get("providers"))
	if len(names) == 0 {
		writeErr(w, http.StatusBadRequest, "no known providers selected")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	fetchCtx, fetchCancel := context.WithTimeout(ctx, 20*time.Second)
	pages, _, _ := s.fetchPages(fetchCtx, names, func(ctx context.Context, name string, p provider.Provider) (provider.SearchPage, error) {
		return s.cachedSearch(ctx, name, p, title, matchOpts)
	})
	fetchCancel()
	pages = s.expandUnifiedPages(ctx, title, names, pages, matchOpts)
	results := s.buildUnified(title, names, pages)
	writeJSON(w, http.StatusOK, map[string]any{"match": s.findUnifiedMatch(title, results)})
}

func (s *server) handleProviderCatalog(w http.ResponseWriter, r *http.Request) {
	name, p, ok := s.providerFor(w, r)
	if !ok {
		return
	}
	section := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("section")))
	if section == "" {
		section = "trending"
	}
	ctx, cancel := context.WithTimeout(r.Context(), providerRequestTimeout)
	defer cancel()
	page, err := s.cachedCatalog(ctx, name, p, section, r.URL.Query())
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"provider":   name,
		"section":    section,
		"results":    page.Results,
		"page":       page.Page,
		"perPage":    page.PerPage,
		"hasMore":    page.HasMore,
		"total":      page.Total,
		"totalPages": page.TotalPages,
	})
}

func (s *server) handleEpisodes(w http.ResponseWriter, r *http.Request) {
	name, p, ok := s.providerFor(w, r)
	if !ok {
		return
	}
	id := r.PathValue("id")
	if !digitsRe.MatchString(id) && name == "aniwatch" {
		writeErr(w, http.StatusBadRequest, "animeId must be numeric")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), providerRequestTimeout)
	defer cancel()
	episodes, err := s.cachedEpisodes(ctx, name, p, id, r.URL.Query())
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	// ?title= asks the gateway to merge AniList thumbnails into any
	// provider's episode list (cachedEpisodes already returned a copy).
	if title := r.URL.Query().Get("title"); title != "" && name != "anilist" {
		s.enrichThumbnails(ctx, episodes, title)
	}
	writeJSON(w, http.StatusOK, map[string]any{"provider": name, "animeId": id, "episodes": episodes})
}

func (s *server) handleServers(w http.ResponseWriter, r *http.Request) {
	name, p, ok := s.providerFor(w, r)
	if !ok {
		return
	}
	id := r.PathValue("id")
	if !digitsRe.MatchString(id) && name == "aniwatch" {
		writeErr(w, http.StatusBadRequest, "episodeId must be numeric")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), providerRequestTimeout)
	defer cancel()
	servers, err := p.Servers(ctx, id, r.URL.Query())
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"provider": name, "episodeId": id, "servers": servers})
}

func (s *server) handleStream(w http.ResponseWriter, r *http.Request) {
	name, p, ok := s.providerFor(w, r)
	if !ok {
		return
	}
	rawURL := r.URL.Query().Get("url")
	u, err := url.Parse(rawURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		writeErr(w, http.StatusBadRequest, "url must be http(s)")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), providerRequestTimeout)
	defer cancel()
	src := p.Stream(ctx, rawURL, r.URL.Query())
	writeJSON(w, http.StatusOK, struct {
		Provider string `json:"provider"`
		provider.Source
	}{Provider: name, Source: src})
}

// queryHeader validates an origin-only header value (scheme://host[:port]).
func queryHeader(r *http.Request, keys ...string) string {
	for _, k := range keys {
		raw := r.URL.Query().Get(k)
		if raw == "" {
			continue
		}
		if u, err := url.Parse(raw); err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" {
			return u.Scheme + "://" + u.Host
		}
	}
	return ""
}

func (s *server) handleHLS(w http.ResponseWriter, r *http.Request) {
	// Per-client throttle before any work; tune with HLS_CLIENT_RPS. Wait
	// only returns an error if r's context is done (client gone), so there's
	// nothing useful left to write.
	if err := s.clientLimiter().Wait(r.Context(), clientIP(r)); err != nil {
		return
	}
	rawURL := r.URL.Query().Get("url")
	u, err := url.Parse(rawURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		writeErr(w, http.StatusBadRequest, "url must be http(s)")
		return
	}
	if !s.hlsHostAllowed(u.Hostname()) {
		writeErr(w, http.StatusForbidden, "host not allowed by HLS_ALLOWED_HOSTS")
		return
	}
	// SSRF guard: public hosts work with HLS_ALLOWED_HOSTS unset, but
	// loopback/private/link-local/metadata/reserved addresses are refused
	// after DNS resolution (and re-checked on every redirect and dial).
	if _, err := s.hlsResolveHost(r.Context(), u.Hostname()); err != nil {
		if errors.Is(err, errHLSBlockedIP) {
			writeErr(w, http.StatusForbidden, "host resolves to a private or reserved address")
		} else {
			writeErr(w, http.StatusBadGateway, "host lookup failed")
		}
		return
	}
	// Set HLS_ALLOWED_HOSTS (comma-separated suffixes) to restrict which hosts
	// may be proxied; explicit entries also opt private hosts in.
	//
	// q carries provider-mandated query params (miruro "bee"'s skip token).
	// They are appended to every fetch because relative URIs inside a playlist
	// resolve without the master URL's query string.
	extraQuery := hls.ParseQueryParams(r.URL.Query().Get("q"))
	if len(extraQuery) > 0 {
		merged := u.Query()
		for k, vs := range extraQuery {
			if _, exists := merged[k]; !exists {
				merged[k] = vs
			}
		}
		u.RawQuery = merged.Encode()
		rawURL = u.String()
	}
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, rawURL, nil)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	req.Header.Set("User-Agent", aniwatch.UserAgent)
	// ref/org let a provider pin the Referer/Origin its CDN expects (megaplay
	// buzz and miruro's vaults reject anything else); otherwise default to the
	// media host's own origin.
	hdrs := hls.Headers{
		Referer: queryHeader(r, "ref", "referer"),
		Origin:  queryHeader(r, "org", "origin"),
		Query:   extraQuery,
	}
	if hdrs.Referer != "" && !strings.HasSuffix(hdrs.Referer, "/") {
		hdrs.Referer += "/"
	}
	if hdrs.Referer == "" {
		hdrs.Referer = u.Scheme + "://" + u.Host + "/"
	}
	req.Header.Set("Referer", hdrs.Referer)
	if hdrs.Origin != "" {
		req.Header.Set("Origin", hdrs.Origin)
	}
	if rg := r.Header.Get("Range"); rg != "" {
		req.Header.Set("Range", rg)
	}
	resp, err := s.hlsHTTPClient().Do(req)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	defer resp.Body.Close()

	finalURL := resp.Request.URL
	if finalURL == nil {
		finalURL = u
	}
	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	isPlaylist := strings.Contains(ct, "mpegurl") || strings.HasSuffix(strings.ToLower(finalURL.Path), ".m3u8")
	if isPlaylist {
		body, err := io.ReadAll(io.LimitReader(resp.Body, maxPlaylistBytes+1))
		if err != nil {
			writeErr(w, http.StatusBadGateway, err.Error())
			return
		}
		if int64(len(body)) > maxPlaylistBytes {
			writeErr(w, http.StatusBadGateway, "playlist exceeds size cap")
			return
		}
		if strings.HasPrefix(strings.TrimSpace(string(body)), "#EXTM3U") {
			w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(resp.StatusCode)
			_, _ = w.Write(hls.Rewrite(body, finalURL, hdrs))
			return
		}
		w.Header().Set("Content-Type", resp.Header.Get("Content-Type"))
		w.WriteHeader(resp.StatusCode)
		_, _ = w.Write(body)
		return
	}

	// Segment-size cap (HLS_MAX_SEGMENT_BYTES) before any public exposure:
	// reject upfront when the upstream declares a size over the cap, and
	// backstop with LimitReader for chunked/unknown-length responses or a
	// lying Content-Length.
	segCap := maxSegmentBytes()
	if resp.ContentLength > segCap {
		writeErr(w, http.StatusBadGateway, "segment exceeds size cap")
		return
	}
	// Never pass upstream Cache-Control through: letting the browser disk-cache
	// video segments is exactly the "storage" we don't want it to consume.
	for _, h := range []string{"Content-Type", "Content-Length", "Accept-Ranges", "Content-Range"} {
		if v := resp.Header.Get(h); v != "" {
			w.Header().Set(h, v)
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(resp.StatusCode)
	if n, err := io.Copy(w, io.LimitReader(resp.Body, segCap)); err != nil {
		log.Printf("hls: segment copy from %s: %v", u.Host, err)
	} else if n == segCap {
		// Probe one more byte: a segment of exactly segCap is fine, only a
		// leftover byte means the cap really truncated it.
		var probe [1]byte
		if m, _ := resp.Body.Read(probe[:]); m > 0 {
			log.Printf("hls: segment from %s hit the %d-byte cap, response truncated", u.Host, segCap)
		}
	}
}
