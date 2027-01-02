# Stream Gateway

A small Go gateway (stdlib only) that exposes **one normalized API** over
multiple streaming backends and proxies their HLS playback. A frontend picks a
provider by name and gets identical response shapes.

Currently wired providers:

| Provider   | Catalog / episodes | Servers / streams | Playback | Notes |
|------------|--------------------|-------------------|----------|-------|
| `aniwatch` | aniwatchtv.ro REST | embed servers → resolver | MP4 + HLS + iframe fallback | resolves megaplay.su, kisskh, megaplay.buzz, vidtube.site, vidmoly.org, gogoanime.me.uk |
| `aniyan`   | `/data/anime?slug=` | `/data/servers?chapter=` | HLS + iframe fallback | every server is a megaplay.buzz link, resolved by the aniwatch resolver |
| `miruro`   | AniList catalog; catalog v1 search/episodes + legacy `__data.json` | catalog v1 `/play` + legacy `/api/sources` | HLS + iframe fallback | upstream API is Cloudflare-gated on some hosts (see below) |
| `reanime`  | `/watch/{slug}/__data.json` | `/api/flix/{anilistId}/{ep}?mal=` | iframe embed | flixcloud.cc embeds (Cloudflare + WASM-encrypted HLS) |
| `anilist`  | AniList GraphQL (`graphql.anilist.co`) | metadata only | – (use a streaming provider) | metadata provider: search, catalog, episode lists; no servers/streams |
| `jikan`    | Jikan-v4-compatible REST (`api.tenrai.org/v1`, MyAnimeList data) | metadata only | – (use a streaming provider) | metadata provider: search, catalog, episode lists; no servers/streams |

## Run

```bash
go run ./cmd/server            # PORT env, default 8080
go test ./...
```

Then open http://localhost:8080 — the embedded React app (built from `web/`)
loads the catalog, search, detail and watch views.

Frontend development (Vite dev server proxies `/api` to `:8080`):

```bash
cd web
npm install
npm run dev                    # http://localhost:5173
npm run build                  # writes internal/api/web/dist (embedded by go build)
```

## Docker / Railway

The repo ships a multi-stage `Dockerfile` (Node → Go → Alpine runtime) and a
`.dockerignore`. The image builds the SPA from source and embeds it, so no
pre-built assets are needed.

```bash
docker build -t stream-gateway .
docker run -p 8080:8080 stream-gateway
```

On Railway (or any Docker host): just point the service at the repo — Railway
detects the `Dockerfile` automatically. The server reads `PORT` and binds
`0.0.0.0`, so platform-injected ports work without changes. Optional env vars
(`HLS_ALLOWED_HOSTS`, `HLS_TRUST_PROXY`, upstream bases/cookies — see
[Environment](#environment)) can be set in the platform dashboard.

## Gateway API

Provider is a path segment: `/api/{provider}/…`.

| Endpoint | Description |
|----------|-------------|
| `GET /api/providers` | List providers + capabilities |
| `GET /api/search?q=…` | Unified cross-provider search (parallel, grouped by canonical/alias/plural-insensitive title keys, expands metadata-derived alternate titles for providers that missed the query, shows which providers have each title; `providers=a,b`, `page`, `per_page`) |
| `GET /api/catalog?section=…` | Unified catalog browse (`trending`, `popular`, `latest`, `upcoming`, `new`, `top`), grouped across providers by canonical/alias/plural-insensitive title keys with metadata-provider fields preferred; `providers=a,b`, `page`, `per_page` |
| `GET /api/match?title=…` | Best unified match for a title across all providers (alias-aware, expands alternate titles for missing streaming providers, prefers groups with a streaming provider; returns `{"match": …}` or `null`) |
| `GET /api/{provider}/search?q=…` | Search anime by name → `{results, page, hasMore, total, …}` (`page`, `per_page`) |
| `GET /api/{provider}/catalog?section=…` | Single-provider catalog section (same paging fields) |
| `GET /api/{provider}/episodes/{animeId}` | Normalized episode list (cached 10 min). Optional `&title=` on streaming providers merges AniList per-episode thumbnails by title match (failures silent, cached 10 min) |
| `GET /api/{provider}/servers/{episodeId}` | Normalized server list (with optional `headers`) |
| `GET /api/{provider}/stream?url=…` | Resolve one server entry to `{source,type,tracks,embed,headers,error}` |
| `GET /api/user` | Viewer state `{history, progress, autoplay, recents, source, watchlist}` keyed by the anonymous `kaze_uid` cookie (sets it when missing or malformed) |
| `POST /api/user` | Update any subset of `history` (≤20), `progress` (≤1000 entries), `autoplay`, `recents` (≤6), `source` (`""`, `"anilist"`, `"jikan"`), `watchlist` (≤100 entries, deduped by `provider`+`animeId`, empty `provider`/`animeId` skipped); body ≤1 MiB, stored state ≤64 KiB |
| `DELETE /api/user` | Clear history, progress, recents, catalog source and watchlist |
| `GET /api/hls?url=…&ref=…&org=…` | Shared HLS proxy: rewrites playlists and forwards `Referer`/`Origin`; refuses loopback/private/link-local/metadata/reserved IPs after DNS resolution and on every redirect/dial (explicit `HLS_ALLOWED_HOSTS` entries opt in) |
| `GET /` | Embedded test UI |

Normalized shapes (`internal/provider`):

```jsonc
// episode
{"number": 1, "id": "37611", "title": "Episode 1", "url": "https://…", "image": "https://…"}

// server
{"type": "sub", "track": "ssub", "name": "sun · icarus-2-1", "url": "https://…",
 "headers": {"Referer": "https://ultracloud.cc/", "Origin": "https://ultracloud.cc"}}

// stream
{"source": "https://…/master.m3u8", "type": "hls", "tracks": [], "embed": "…",
 "headers": {"Referer": "https://megaplay.buzz/"}}

// viewer state
{"history": [{"provider": "anilist", "animeId": "20", "title": "Naruto",
              "episodeId": "1", "episodeNumber": 1, "progress": 42.5,
              "duration": 1440, "updatedAt": 1700000000000}],
 "progress": {"anilist": {"1": [42.5, 1440]}},
 "autoplay": true, "recents": ["naruto"], "source": "anilist",
 "watchlist": [{"provider": "anilist", "animeId": "20", "title": "Naruto",
                "image": "https://…/poster.jpg"}]}
```

`episode.image` is optional: streaming providers leave it empty and the gateway
merges it from AniList when the request includes the title (see above).

## UI flow

0. The home view shows a featured **Trending** hero, a **Continue watching**
   rail (server-side history + progress), and catalog rows for Trending /
   Popular / Latest / New / Upcoming / Top, each with Load more pagination. A
   source picker (**All sources / AniList**) scopes the metadata
   behind those rows and is remembered per viewer; the **Discover** page
   (`/discover`) shows the same catalog rows with the same picker, and each
   row links to its own section page (`/discover/trending`, `/discover/top`,
   `/discover/popular`, `/discover/latest`, `/discover/new`,
   `/discover/upcoming`) — a full poster grid with Load more and the same
   picker.
1. Search by name with scope **all providers** (unified, deduped by canonical
   title variants such as season numbering and `(Dub)` tags) or a single
   provider.
2. Click a result → **detail view**: poster, title, format, year, status,
   episode count, genres, synopsis, and provider tabs for sources that have it.
   AniList is metadata-only, so it never appears as a watch source (the
   backend `jikan` provider is hidden from the UI and only enriches merged
   results); opening a title on AniList automatically resolves its
   streaming providers via `GET /api/match?title=…&providers=<streaming>`
   and jumps to the first one that carries it, keeping every streaming
   provider as a selectable tab. An "Add to list" toggle saves the title to
   the viewer's server-side watchlist (`/api/user` `watchlist`).
3. Pick a provider tab → episodes load for that provider (filter/sort, watched
   markers, Continue/Start button; per-episode thumbnails are merged from
   AniList by title match).
4. Pick an episode → **watch view**: servers load; the first SUB server plays
   automatically (HLS through `/api/hls`, MP4 directly, or iframe embed as
   fallback), with auto-fallback to the next server on failure, prev/next
   episode, autoplay-next toggle, resume progress and episode sidebar.
5. `← Details` returns to the title; browser back keeps the previous result list.

### Playback logic

- Status reflects real media events (`playing`, `waiting`/buffering, `pause`,
  `ended`); if the browser blocks unmuted autoplay it shows
  `Ready — press play` instead of claiming it is playing.
- HLS: hls.js retries fatal network errors twice (`startLoad`) and media errors
  twice (`recoverMediaError`); if it still fails, the next untried server for
  the episode is selected automatically (up to 4 attempts per episode).
- MP4 / native HLS errors and `/stream` resolve errors use the same
  next-server fallback; embeds load in an iframe with autoplay/fullscreen
  permissions.
- Every switch tears down hls.js, MSE buffers, videos and iframes, and stale
  async resolutions are ignored via a playback token.

### Viewer state

History, per-episode progress, the autoplay-next toggle, recent searches, the
catalog source preference and the watchlist live **server-side in memory**
(`internal/api/userdata.go`), keyed by an anonymous `HttpOnly` `kaze_uid`
cookie (1 year, `SameSite=Lax`, `Secure` behind HTTPS). Cookies must be a
server-issued 22-character random ID; missing or malformed values are replaced
with a fresh one. The watchlist holds up to 100 entries
(`{provider, animeId, title, image?}`), deduplicated by `provider`+`animeId`
(keeping the first occurrence, entries missing `provider` or `animeId`
skipped); `DELETE /api/user` clears it along with the other state. The store is
bounded: at most 2000 viewers (least-recently-used eviction, 7-day idle TTL),
≤64 KiB serialized state per viewer, ≤1000 progress entries, and capped
field lengths; invalid JSON (including trailing data) or oversized states are
rejected with a generic 400. The SPA hydrates from `GET /api/user` on load and debounces
mutations to `POST /api/user` (700 ms, `keepalive`); the browser stores nothing
persistent, only `sessionStorage` navigation handoff. Restarting the server
clears viewer state; it is not shared across multiple processes.

Playback flow: `search?q=…` → pick a result `id` → `episodes` → pick an
episode `id` → `servers` → pick a server → `stream` with its URL (and
`referer`/`origin` from `server.headers`) → for `type:"hls"` load
`/api/hls?url=<source>&ref=<headers.Referer>&org=<headers.Origin>` in hls.js.
`type:"embed"` means use `<iframe src="server.url">` (or `stream.embed`).

## IDs per provider

Search results return the exact `id` that `episodes` expects, so the UI just
passes it through. Under the hood:

| Provider | Anime ID | Episode ID | Search source |
|----------|----------|------------|---------------|
| `aniwatch` | numeric animeId (e.g. `37608`) | numeric episode id (e.g. `37611`) | `/wp-json/v1/otakuthemes/search/suggestions?keyword=` HTML → each anime page's `data-animeid` |
| `aniyan` | anime slug (e.g. `naruto-eybxz`) | chapter id (e.g. `16638`) | `/data/suggest?q=` |
| `miruro` | 32-char miruro id, or numeric AniList id (auto-resolved) | `"{animeId}:{episodeNumber}"` | `/api/v1/anime?q=…&limit=15&is_adult=false` (XOR+gzip) |
| `reanime` | anime slug (e.g. `black-clover-a3mdqg`) | `"{slug}:{episodeNumber}"` | `/search/__data.json?q=` (SvelteKit devalue) |
| `anilist` | numeric AniList id (e.g. `20`) | episode number (`"1"`…) | GraphQL `Page.media(search:…)` |
| `jikan` | numeric MAL id (e.g. `1`) | episode number (`"1"`…) | REST `/anime?q=…&sfw=true` |

## Provider notes

### aniwatch

Native API: `https://aniwatchtv.ro/wp-json/v1/otakuthemes/`
(`episode/list/{animeId}`, `episode/servers?episodeId=…`). Server `data-hash`
is base64 of the embed URL. Resolvers live in `internal/aniwatch`:

- **Catalog:** home page HTML sections (Trending, Latest Episode, New On
  Aniwatch, Top Upcoming) parsed into cards and enriched like search results.
- **Search:** WordPress search API `/wp-json/wp/v2/search?search={q}&per_page=&page=`
  returns paginated episode posts; episode URLs are collapsed to anime slugs,
  mapped to anime pages (`data-animeid`), and enriched with poster, status and
  episode count (`episode/list/{id}` `totalItems`, cached 10 min). Falls back
  to `search/suggestions?keyword=` (top 5) if WP search fails.

- **megaplay.su** → `megavid.buzz/…/source` JSON (MP4 + VTT) or embed page HLS.
- **kisskh.megaplay.su** → `#player-payload` JSON (HLS).
- **megaplay.buzz** / **vidtube.site** → embed page gives `data-id` + `base_url`;
  `{base_url}stream/getSources?id=…` (needs `X-Requested-With`) returns caption
  tracks plus AES-256-CBC `enc`; decrypt with zero-padded key
  `i?LMTAx0Q6,:}50U` / IV `W0;27ToaUpl_P%'c` → HLS master (1080p/720p/480p).
  CDN requires `Referer: https://<provider>/`.
- **vidmoly.org** → JW Player config with signed HLS master (720p/480p);
  CDN requires `Referer: https://vidmoly.org/`.
- **gogoanime.me.uk** → iframe wrapper around megaplay.buzz (unwrapped).
- **zokoanime.video** → player config is XOR+base64 (`otaku-embed-v1`), but its
  CDN (`hls.dramahot.top`) answers Cloudflare 403 from this server, so it stays
  on the iframe fallback.

### miruro

Captured in `miruro.to.har`. Two upstream generations are supported:

- **Catalog v1 (search/episodes/play):**
  - `GET /api/v1/anime?q={query}&limit=15&is_adult=false` → search results
  - `GET /api/v1/anime?anilist_id_in=<anilistId>&limit=100` → miruro title id
  - `GET /api/v1/anime/{id}/episodes` → episodes (`kind:"regular"` only)
  - `GET /api/v1/anime/{id}/episodes/{n}/play` → tracks/providers/servers/streams
  - Responses are gzip-compressed JSON XORed with the ASCII key
    `miruro/catalog`.
- **Legacy (fallback, as captured):**
  - `GET /api/sources?id=<animeId>&n=<episode>` → same play shape (plain JSON)
  - `GET /watch/{id}/{slug}/__data.json?ep=1` → SvelteKit streamed devalue;
    episode list under `episodesData` (resolved through `Promise` chunks).

**Catalog rows** (`Catalog`) are served from AniList GraphQL — not miruro's
catalog — so they work even when miruro.to is Cloudflare-blocked; IDs are
AniList-keyed, matching the search fallback IDs below.

Miruro episode IDs in the gateway are `"{animeId}:{episodeNumber}"`. The
episodes endpoint also accepts a numeric AniList id (resolved automatically),
and an optional `?slug=` for the legacy watch-page fallback.

Each miruro server carries CDN `headers` (`Referer`, `Origin`) that must be
forwarded by `/api/hls`; the gateway returns them in `server.headers` and the
UI passes them as `ref`/`org`.

**Cloudflare caveat / graceful degradation:** miruro.to (and its mirrors) answer
`403` challenge pages to this server's IP. The adapter surfaces that as a
`502` with the upstream status; set `MIRURO_BASE` (e.g. a mirror or proxy
origin) and optionally `MIRURO_COOKIE` / `MIRURO_UA` to point it at a
reachable origin. Stream CDNs themselves are reachable and were verified
through `/api/hls` using URLs from the HAR.

When miruro itself is blocked, the provider degrades automatically instead of
failing:

- **Search** falls back to AniList GraphQL through the shared AniList client
  (honors `ANILIST_BASE`, shares the concurrency cap, query cache and 429
  retries), returning AniList-keyed IDs (e.g. `20` for Naruto).
- **Episodes** for numeric AniList IDs use the matched provider's episode list
  (real titles, IDs remapped to `"{anilistId}:{n}"`), falling back to AniList's
  episode count when no provider matches.
- **Servers** fall back to matching the AniList title against `aniyan` and
  `aniwatch` (shared `internal/titlematch` scoring, exact/near-exact only),
  returning that provider's servers prefixed with `aniyan ·` / `aniwatch ·`.
  If no strict match exists, titles that start with the query (e.g.
  `Doraemon (2005)` for `Doraemon`) are tried as a last-resort prefix fallback,
  longest series first; episode lists still only use strict matches.
  Playback then goes through the shared resolvers. Matches and servers are
  cached for 5 minutes. Upstream 403 HTML challenge pages are reported as a
  short `HTTP 403 (Cloudflare challenge; …)` message instead of raw HTML.
- **Circuit breaker:** after 3 consecutive 403s the origin is marked
  unreachable for 5 minutes and every search/episodes/servers call skips the
  live request entirely, going straight to the fallback (a 200 anywhere
  resets it). After the cooldown a single half-open probe is admitted; other
  callers keep fast-failing until it reports a result. Without it, every
  request pays for a doomed round-trip to a Cloudflare challenge page.
- The real miruro path is still tried first and used whenever `MIRURO_BASE` is
  reachable.

### aniyan

Captured in `aniyan.to.har` (assets + watch page) and completed from the live
site JS (`/assets/js/pages/watch.js`, `at-api.js`):

- **Catalog:** `/data/home` `lists` (`trending`, `top_week` → popular,
  `latest_episode` → latest, `upcoming`, `new_release`, `top_day` → top)
  resolved against the inline `anime` array.
- **Search:** `GET /data/suggest?q={query}` → `anime[]` (`slug`, `title`,
  `poster`, `type`, `year`, `ep_count`).
- **Episodes:** `GET /data/anime?slug={slug}` → `anime.chapters[]`
  (`id` = chapter id, `chapter_number`, `title`). Gateway episode IDs are the
  chapter id; `anime` may be an object or a list (matched by `slug`).
- **Servers:** `GET /data/servers?chapter={chapterId}` → `servers: {sub, dub,
  hsub, raw: [{name, link, skip_data}]}`. `hsub`/`raw` are normalized to
  `sub` and keep their original track name.
- **Playback:** every `link` is a `https://megaplay.buzz/stream/...` URL and
  is resolved by the shared megaplay.buzz resolver (AES `enc` → HLS master,
  `Referer: https://megaplay.buzz/`).

### reanime

Captured in `reanime.cz.har` and re-verified live:

- **Search:** `GET /search/__data.json?q={query}` → SvelteKit devalue with
  `initial.results[]` (`anime_id`, `title`, `cover_image`, `format`, `status`,
  `season_year`, `episodes`). The payload holds the whole result set, so
  `page` / `per_page` are sliced locally (`total` from the payload).
- **Episodes:** `GET /watch/{slug}/__data.json?ep=N` → SvelteKit single-line
  devalue (`nodes[2].data`): `anime` (`anime_id`, `anilist_id`, `mal_id`,
  `themoviedb_id`) and `episodes[]` (`episode_number`, `title`, `playable`).
  Gateway episode IDs are `"{slug}:{episodeNumber}"`; non-playable entries are
  skipped.
- **Servers:** `GET /api/flix/{anilistId}/{ep}?mal={malId}` →
  `servers[]` with `serverName` (HD-1/HD-2/H-SUB), `dataType`
  (`sub`/`dub`/`s-sub`/`s-dub`) and `dataLink` (a flixcloud.cc embed).
- **Playback:** `dataLink` is a `https://flixcloud.cc/e/{id}?v=N` embed. The
  resolver returns it as `type:"embed"` with reanime's own `autoPlay`, `skI`,
  `skO`, `project_r_ts` parameters. flixcloud sits behind a Cloudflare managed
  challenge and encrypts its HLS manifest with rotating WASM-derived AES keys,
  so direct extraction is not implemented — playback uses the iframe.

### anilist

Metadata-only provider over the AniList GraphQL API
(`https://graphql.anilist.co`, override with `ANILIST_BASE`). It supplies
search, catalog rows and episode lists, but no playable streams — "Playback"
stays with the streaming providers.

- **Catalog:** `Page.media(type: ANIME, sort:, status:)` mapped from the gateway
  sections: `trending` → `TRENDING_DESC`, `top` → `SCORE_DESC`, `popular` →
  `POPULARITY_DESC`, `latest` → `SCORE_DESC` + `RELEASING`, `new` →
  `START_DATE_DESC` + `RELEASING`, `upcoming` → `POPULARITY_DESC` +
  `NOT_YET_RELEASED`. Unknown sections fall back to `top`.
- **Search:** `Page.media(search: {q})` returning AniList-keyed IDs (e.g. `20`
  for Naruto), romanized/English title fallback, poster, format, status, year,
  episode count, genres and HTML-stripped description. Alternate titles
  (romaji/English/native/synonyms) are attached internally to each result for
  unified grouping/ranking and alternate-title search expansion. A pure-numeric `q` is
  resolved directly as an AniList media ID (`Media(id:)`) so direct detail
  URLs (`/anime/anilist/{id}`) can hydrate their metadata.
- **Episodes:** requires a numeric AniList ID. Uses `streamingEpisodes` titles
  (trimmed of the `Episode N - ` prefix) when AniList has them, otherwise
  numbers 1..N from `episodes`. Episode IDs are the 1-based episode numbers.
- **Servers / streams:** not supported. `servers` returns an error and `stream`
  a `type:"error"` source pointing at a streaming provider
  (`aniwatch`, `aniyan`, `miruro`, `reanime`).
- **Client:** shared process-wide (`SharedClient`) with a 2-call concurrency
  cap, query cache (500 entries / 5 min) + singleflight, and up to 2 retries on
  HTTP 429 with an 800ms delay. Miruro's catalog/search fallback reuses the
  same client.

### jikan

Metadata-only provider over a Jikan-v4-compatible REST API — MyAnimeList data.
The original public Jikan API (`api.jikan.moe`) was discontinued on October 1,
2026, so the default base is Tenrai (`https://api.tenrai.org/v1`, Jikan v4
schema, 4 req/s and 120 req/min per IP). Override with `JIKAN_BASE` to point
at a self-hosted Jikan instance or another Jikan-v4-compatible API. Like
anilist it supplies search, catalog rows and episode lists, but no playable
streams.

- **Catalog:** REST paths mapped from the gateway sections: `trending` →
  `/top/anime?filter=airing`, `popular` → `/top/anime?filter=bypopularity`,
  `latest` → `/seasons/now`, `new` → `/anime?status=airing&order_by=start_date&sort=desc`,
  `upcoming` → `/seasons/upcoming`, `top` → `/top/anime`. Unknown sections
  fall back to `top`.
- **Search:** `/anime?q=…&sfw=true` returning MAL-keyed IDs (e.g. `1` for
  Cowboy Bebop), English title preferred with romanized fallback, poster,
  format, status, year (falling back to `aired.prop.from.year`), episode
  count and HTML-stripped synopsis. A pure-numeric `q` resolves directly via
  `GET /anime/{id}` so direct detail URLs (`/anime/jikan/{id}`) can hydrate
  their metadata.
- **Episodes:** `GET /anime/{id}/episodes`, following Jikan's pagination up
  to 30 pages (3000 episodes) so long series are complete; episode IDs are the
  1-based episode numbers.
- **Servers / streams:** not supported. `servers` returns an error and
  `stream` a `type:"error"` source pointing at a streaming provider.
- **Client:** shared process-wide with a 2-call concurrency cap, up to 2
  retries on HTTP 429/403 (honoring `Retry-After`, otherwise 1s), and a
  response cache (500 entries / 5 min) + singleflight. A network-error circuit breaker
  (3 consecutive failures → 5-min fast-fail, then a single half-open probe;
  body-read failures count as network errors) keeps an unreachable origin from
  stalling unified requests; cached responses are still served.

## Environment

| Variable | Default | Purpose |
|----------|---------|---------|
| `PORT` | `8080` | HTTP listen port |
| `MIRURO_BASE` | `https://miruro.to` | Miruro origin (mirror / proxy) |
| `MIRURO_COOKIE` | – | Cookie header (e.g. Cloudflare clearance) |
| `MIRURO_UA` | desktop Chrome UA | User-Agent override |
| `ANIYAN_BASE` | `https://aniyan.to` | Aniyan origin |
| `ANIYAN_UA` | desktop Chrome UA | User-Agent override |
| `REANIME_BASE` | `https://reanime.cz` | Reanime origin |
| `REANIME_UA` | desktop Chrome UA | User-Agent override |
| `ANILIST_BASE` | `https://graphql.anilist.co` | AniList GraphQL endpoint (also used by miruro's fallback) |
| `JIKAN_BASE` | `https://api.tenrai.org/v1` | Jikan-v4-compatible (MyAnimeList) REST endpoint; point at a self-hosted Jikan for higher limits |
| `HLS_ALLOWED_HOSTS` | – (any public host) | Comma-separated host suffixes `/api/hls` may proxy (e.g. `megaplay.buzz,coastgoldhoney.top`); explicit entries also allow private/loopback hosts |
| `HLS_MAX_SEGMENT_BYTES` | `67108864` (64 MiB) | Cap on one HLS segment response; larger segments are refused |
| `HLS_CLIENT_RPS` | `20` | Per-client-IP `/api/hls` requests/second (non-finite/invalid values fall back to the default) |
| `HLS_TRUST_PROXY` | – | Set to `1` behind a reverse proxy so `X-Forwarded-For` keys the per-client throttle (honored only when the socket peer is loopback/private) |
| `UPSTREAM_RPS` | `8` | Per-host requests/second limit for metadata calls (search, episodes, servers, resolvers) |

## Layout

```
cmd/server/main.go          entrypoint
internal/provider/          normalized types + Provider interface
internal/aniwatch/          aniwatch client, embed resolvers, adapter
internal/aniyan/            aniyan client + adapter
internal/miruro/            miruro client (catalog v1 + legacy), adapter
internal/reanime/           reanime client (devalue __data.json + flix), adapter
internal/anilist/           AniList GraphQL client + metadata-only adapter (shared with miruro fallback)
internal/jikan/             Jikan REST v4 client + metadata-only adapter (MyAnimeList data)
internal/cache/             generic bounded TTL cache (search pages, episode lists, fallback servers)
internal/titlematch/        title normalization + canonical/loose group keys + alias-aware similarity scoring (unified grouping/ranking, fallback matching)
internal/httpx/             HTTP clients with per-host token-bucket rate limiting
internal/hls/               playlist rewriter (carries Referer/Origin)
internal/api/               gateway routes, HLS proxy, viewer state (userdata.go), embedded SPA (internal/api/web/dist, built from web/)
web/                        Vite + React + TypeScript + Tailwind v4 frontend
```

## Known limitations

- `/api/hls` proxies any public http(s) host unless `HLS_ALLOWED_HOSTS` is
  set; loopback/private/link-local/metadata/reserved IPs are always refused
  after DNS resolution and re-checked on every redirect and dial. Explicit
  `HLS_ALLOWED_HOSTS` entries opt private hosts in; set a host allowlist
  before public exposure to restrict which public hosts may be proxied.
- Miruro live API is Cloudflare-blocked from this environment; logic is
  covered by unit tests with inline fixtures, CDN playback verified directly.
- Miruro's provider config (`proxy.rotate`, `hls.segments.origin`,
  `hls.query`) is partially implemented: `hls.query` params (the `bee`
  provider's `skip` token) are parsed from play responses, remembered per
  media host and attached by `stream` as `query`; the frontend relays them to
  `/api/hls?q=…`, which appends them to every playlist/segment fetch (relative
  segment URIs resolve without the master URL's query, so the token would
  otherwise be lost). `hls.segments.origin` routing is served by `/api/hls`
  itself; `proxy.rotate` (rotating multiple proxy origins) stays unimplemented —
  the gateway has a single proxy origin.
- Reanime playback is iframe-only: flixcloud.cc challenges this server with
  Cloudflare and its HLS is WASM/AES encrypted. The embed URL is returned
  decorated the same way reanime's own player does.
- The supplied `reanime.cz.har` and `aniyan.to.har` files are truncated
  mid-download; missing requests were recovered from the live sites' JS
  (`at-api.js`, `watch.js`, `nodes_48…js`).
- Signed stream URLs expire (~20–30 min); resolve per click, never cache.
- Viewer state (`/api/user`) is in-memory and keyed by one cookie: lost on
  server restart and not shared across multiple instances. It is bounded
  (2000 viewers LRU + 7-day idle TTL, ≤64 KiB per viewer) and only accepts
  server-issued 22-character cookie IDs.
