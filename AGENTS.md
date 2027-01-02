# Repository Guidelines

Stream Gateway — a Go (stdlib-only) anime streaming gateway with an embedded React SPA. This file is the operating guide for AI assistants working in this repo.

## Project Overview

- **Purpose**: expose one normalized JSON API over 6 anime providers and proxy their HLS playback. Frontend picks a provider by name and gets identical response shapes (`internal/provider`).
- **Providers**: `aniwatch`, `aniyan`, `miruro`, `reanime` (streaming), `anilist` (metadata-only: search/catalog/episodes; `Servers`/`Stream` return "use a streaming provider"), `jikan` (metadata-only: MyAnimeList data via Jikan REST v4; search/catalog/episodes; `Servers`/`Stream` error like anilist).
- **Frontend**: React 19 + Vite 8 + Tailwind v4 SPA ("kaze"), built into `internal/api/web/dist` and embedded into the Go binary; served at `/`. Per-viewer state (history, progress, watchlist, prefs) lives server-side via `/api/user`.
- **Docs**: `README.md` is the canonical human doc (API, UI flow, per-provider notes, env table, layout, limitations) and documents all 6 providers. Keep it in sync when changing providers, env vars, or routes. `SKILL.md` and `SKILL (1).md` are unrelated generic motion-design skill docs, not repo conventions.

## Architecture & Data Flow

```
cmd/server/main.go        → api.New() → http.ServeMux → handlers (internal/api)
                              │
                              ├── providers map: aniwatch, aniyan, miruro, reanime, anilist, jikan
                              │      each implements provider.Provider (internal/provider)
                              ├── shared: cache (TTL + singleflight), httpx (rate-limited client),
                              │           hls (playlist rewriter), titlematch (scoring)
                              ├── userdata: in-memory per-viewer state keyed by kaze_uid cookie (userdata.go)
                              └── GET / → embedded SPA from internal/api/web/dist
```

```mermaid
flowchart LR
  SPA[web/src] -->|/api/*| API[internal/api]
  API --> CV[cache TTL+singleflight]
  CV --> P1[aniwatch]
  CV --> P2[aniyan]
  CV --> P3[miruro + fallback.go]
  CV --> P4[reanime]
  CV --> P5[anilist]
  CV --> P6[jikan]
  P1 & P2 & P3 & P4 & P5 & P6 --> H[internal/httpx]
  API -->|GET /api/hls| HLS[internal/hls rewriter]
  API -->|GET/POST/DELETE /api/user| UD[userdata.go in-memory store]
```

- **Unified search/catalog** (`GET /api/search`, `/api/catalog`): `selectProviders` → `fetchPages` spawns one goroutine per provider (panic-recovered, 20s/25s context timeout) → `cachedSearch`/`cachedCatalog` (500 entries / 10 min + `cache.Group` singleflight) → `buildUnified` (`s.buildUnified` knows metadata providers) unions results by `titlematch.GroupKey`/`LooseKey` and `SearchResult.Aliases` (canonical non-alphanumeric + season/part spelling + `(Dub)`/`(TV)` qualifiers, plural-insensitive loose keys, romaji/English/native/synonym aliases from anilist/jikan/miruro/reanime), prefers metadata-provider fields for merged groups, and ranks with `titlematch.RankAny`/`MatchScore` (catalog by provider coverage/list position) → response `{results, page, perPage, hasMore, errors?}`. Search/match also run `searchExpansions`/`expandUnifiedPages`: when a provider has no result matching the query or any known target alias, it is re-queried with alternate metadata-derived titles (e.g. romaji ↔ English) and the results are merged. `GET /api/match?title=…` reuses the same fan-out and `findUnifiedMatch` to return the best alias-aware group, preferring groups carrying a non-metadata provider (then more providers). `warmCatalogsLoop` pre-fills every provider's first catalog page (per_page 18) on startup and every 5 min. `fetchPages` returns partial pages (with deadline errors for pending providers) when the request context expires instead of hanging on a slow provider.
- **Per-provider endpoints**: `GET /api/providers`, `GET /api/{provider}/{search,catalog,episodes/{id},servers/{id},stream}`, `GET/POST/DELETE /api/user`, `GET /api/hls`. `providerFor` validates name (404), input errors → 400, upstream errors → 502; unknown fields land in `{"error": ...}`.
- **Episode thumbnails**: `GET /api/{provider}/episodes/{id}?title=<show>` merges AniList per-episode images into any streaming provider's list via `enrichThumbnails` (titlematch `MatchScore >= 45` — canonical/alias/strict/prefix; cached 10 min including misses; failures silent).
- **Viewer state** (`internal/api/userdata.go`): history (≤20), per-episode `progress[provider][episodeId]=[time,duration]`, `autoplay`, `recents` (≤6), catalog `source` (`""|"anilist"|"jikan"`), `watchlist` (≤100 `WatchlistEntry{provider, animeId, title, image?}`, deduped by `provider`+`animeId` keeping the first occurrence, entries with empty `provider`/`animeId` skipped); in-memory, cookie `kaze_uid` (`HttpOnly`, 1y), cleared on server restart. `POST /api/user` accepts partial JSON fields; `DELETE` clears all. Not multi-process safe.
- **Playback**: SPA picks a `sub` server → `api.stream` → `p.Stream` resolves to `Source{type: hls|mp4|embed}`. `handleStream` always returns 200; failures are encoded in `Source.Error`. `hls` URLs go through `/api/hls` (playlist rewrite, `ref`/`org` Referer/Origin, `q` query-param relay); `embed` → iframe; `mp4` → direct `<video>`. Watch auto-falls through up to 4 servers.
- **Fallback chains** (preserve when editing):
  - aniwatch: WP search API → `suggestionSearch`; meta enrichment concurrent (semaphore 6).
  - miruro: catalog v1 → legacy/SvelteKit `__data.json`; search/catalog → AniList GraphQL; episodes/servers → title-matched aniyan then aniwatch (`titlematch.Score >= 50`); circuit breaker 3 consecutive 403s → skip origin 5 min.
  - aniwatch/aniyan/reanime `Stream`: embed resolvers per host; unknown host → `type:"embed"` with `Embed`/`Error`.
  - anilist: metadata-only; sections `trending`/`top`/`popular`/`latest`/`new`/`upcoming` mapped to GraphQL sorts (`trending`→`TRENDING_DESC`, unknown → `top`); results attach `Aliases` from romaji/English/native/userPreferred/synonyms; `Servers` errors and `Stream` returns `type:"error"`; shared client retries 429 ×2 (800ms), 2-slot semaphore, query cache 500/5 min; `Episodes` populates `Episode.Image` from `streamingEpisodes.thumbnail`, and the API layer (`handleEpisodes` + `?title=`) merges those thumbnails into every streaming provider's episode list (title-matched, cached per title 10 min, silent on failure).
  - jikan: metadata-only over Jikan REST v4; sections mapped to REST paths (`trending`→`top/anime?filter=airing`, `popular`→`bypopularity`, `latest`→`seasons/now`, `new`→airing by start_date desc, `upcoming`→`seasons/upcoming`, `top`→`top/anime`, unknown→`top`); results attach `Aliases` from titles/title_synonyms/title_japanese; pure-numeric search queries resolve via `GET /anime/{id}` (anilist: `Media(id:)`) so direct detail URLs hydrate their metadata; shared client: 2-slot semaphore, 429/403 retry ×2 (1s), response cache 500/5 min + singleflight; network-failure circuit breaker (3 fails → 5-min fast-fail, cached responses still served); `Servers`/`Stream` error like anilist.
- **HLS param relay**: miruro `play` config `hls.query` is remembered per host (`rememberQuery`) → `Source.Query` → `/api/hls?q=` → merged into every upstream fetch and carried through `hls.Rewrite`.

## Key Directories

```
cmd/server/           process entry point (PORT, timeouts, graceful shutdown)
internal/api/         routes, provider registry (New), unified fan-out, HLS proxy, embedded SPA, caches, userdata.go (server-side viewer state)
internal/provider/    Provider interface + normalized models (Episode, Server, Track, Source, Info, SearchResult), PageOpts, Paginate, UpstreamError
internal/{aniwatch,aniyan,miruro,reanime,anilist,jikan}/
                      one package per provider: client/parsing + provider methods (+ *_test.go)
internal/cache/       generic bounded TTL Cache[T] + singleflight Group
internal/httpx/       pooled transport + per-host token-bucket Limiter (UPSTREAM_RPS)
internal/hls/         m3u8 playlist rewriter + proxy URL builder
internal/titlematch/  Norm / GroupKey / LooseKey / Same / Score / ScoreAny / PrefixScore / Rank / RankAny / MatchScore
web/                  Vite + React + TS SPA; builds into internal/api/web/dist
web/src/pages/        Home, Search, Discover, Section, AnimeDetail, Watch, NotFound
web/src/components/   Layout, Player (hls.js/iframe/mp4), AnimeCard, AnimeRow, SourcePicker, ui primitives
web/src/lib/          api.ts, useCatalog.ts, storage.ts, types.ts, utils.ts
```

## Development Commands

Run Go commands from repo root; web commands from `web/`.

```bash
# Backend
go run ./cmd/server                 # PORT env, default 8080, binds 0.0.0.0
go build ./...                      # or: go build -o aniwatch-server ./cmd/server
go test ./...                       # full suite
go vet ./...
gofmt -w .                          # standard gofmt; no custom config
```

```bash
# Frontend
cd web
npm install                         # or npm ci (package-lock.json is the only lockfile)
npm run dev                         # Vite dev, proxies /api → http://localhost:8080
npm run build                       # tsc --noEmit && vite build → internal/api/web/dist
npm run preview
npm exec -- tsc --noEmit            # typecheck only (no dedicated script)
```

- **Rebuild before Go build for any frontend change**: `go build` embeds `internal/api/web/dist`, which is gitignored. Run `npm run build` in `web/` first (Docker does this automatically); otherwise Go embeds stale UI or fails to embed if `dist` is missing.
- Vite dev proxy target is hardcoded to `:8080`; if you run the backend on another `PORT`, update `web/vite.config.ts` or the proxy misses.
- No Makefile, shell scripts, CI workflows, linter configs, or test scripts exist; `Dockerfile` + `.dockerignore` (multi-stage Node → Go → Alpine, builds the SPA from source) support Docker/Railway deploys.

## Code Conventions & Common Patterns

### Backend (Go, stdlib only)
- **Package layout**: `internal/<provider>` holds `Client` (`NewClient()` reads env), `Provider` implementing `provider.Provider`, `NewProvider()`, plus unexported pure parse helpers. All Go is stdlib; **do not add modules** unless required — there is no `go.sum`.
- **Adding a provider**: implement the 6 `Provider` methods → register in the `providers` map in `internal/api/api.go` (`New()`) → add to `PROVIDER_ORDER` and `PROVIDER_META` in `web/src/lib/utils.ts` → rebuild SPA → document in `README.md`.
- **Errors**: wrap with context (`fmt.Errorf("miruro: search: %w", err)`), chain fallback errors in the message (`"%v (anilist fallback: %v)"`), use `provider.UpstreamError(status, contentType, body)` for upstream failures (truncates bodies, collapses Cloudflare 403). Handlers map to JSON `{"error": ...}`; `Stream` failures go in `Source.Error`, not HTTP status. `withRecover` handles panics in handlers and `fetchPages` goroutines.
- **HTTP/context**: every upstream request uses `http.NewRequestWithContext`; use `httpx.Client(20 * time.Second)` and `httpx.Default` limiter; cap body reads with `io.LimitReader` (1–8 MiB). API uses `streamTransport` (no overall timeout) for HLS.
- **Concurrency**: `sync.WaitGroup` + buffered-channel semaphore (cap 4–6) for bounded fan-out; goroutine+channel for provider fan-out; `cache.Group` for singleflight; `sync.Once` for lazy clients; `sync.Mutex` for shared maps/breakers. No `errgroup`. `cache.Group` shares the initiating call's context and cleans up on panics.
- **Caching**: cache successful results only; TTLs: API search/catalog/episodes 10 min (500 entries), fallback/anilist/jikan 5 min, aniwatch meta 2000/10 min, aniwatch home 4/2 min. **Signed stream URLs expire in 20–30 min — resolve per click, never cache streams.** Return defensive copies from cached slices.
- **Streaming caveats** (from README limitations): miruro `hls.query` params (e.g. `bee` `skip` token) are parsed from play responses, remembered per host, and relayed via `stream.query` → `/api/hls?q=`; `hls.segments.origin` is served by `/api/hls`; `proxy.rotate` (multiple proxy origins) is unimplemented.
- **JSON**: decode into local structs; `json.RawMessage` for polymorphic fields; tolerant helpers (`toInt`, `str`, `rawTitle`, `rawCover`, ...); camelCase JSON tags matching `internal/provider` models.
- **Config**: `os.Getenv` only (no flags, no `.env` loader). New env vars: read in constructor/helper with a hardcoded default, add to the README env table, and ensure the default works unset.
- **HTML parsing**: package-level `regexp.MustCompile` + `html.UnescapeString`; no HTML parser dependency.
- **Logging**: stdlib `log` only; normal request paths are silent. No request-logging middleware.

### Frontend (React 19 + TS strict + Tailwind v4)
- **Routing**: lazy pages in `web/src/App.tsx` under `<Layout/>` (`/`, `/search`, `/discover`, `/discover/:slug`, `/anime/:provider/:id`, `/watch/:provider/:animeId/:episodeId`). `Discover` is the hub: one `AnimeRow` per section from `CATALOG_SECTIONS` (`web/src/lib/sections.ts`), each linking ("View all") to its own `Section` page (full poster grid + Load more + `SourcePicker`); both take the metadata `SourcePicker` (`All sources` / `AniList` / `MyAnimeList`).
- **Data**: no global store/query library. Local state only; `useCatalogSection` (`web/src/lib/useCatalog.ts`, `PER_PAGE = 18`) for catalog rails. All fetches go through the single `api` object in `web/src/lib/api.ts` (throws `Error(data.error || status)`; `decodeEntities` on text; pass `AbortSignal`; guard with `signal.aborted`). Tag state by key (e.g. `episodesFor`, `serversFor`) to ignore stale responses.
- **Viewer state**: `web/src/lib/storage.ts` keeps an in-memory mirror hydrated once from `GET /api/user` (`userReady()` promise; consumers re-read after it settles) and debounces mutations to `POST /api/user` (700ms, `keepalive: true`) — history, progress, autoplay, recents, catalog source, watchlist. No localStorage keys. `sessionStorage` holds per-tab navigation handoff only: `kaze.anime.v1.*`, `kaze.watch.v1.*`. Single-entry history removal is client-side (`removeHistory` mutates the mirror, then the POST flushes the whole list).
- **Styling**: Tailwind v4 CSS-first (`@import "tailwindcss"` in `web/src/index.css`, theme via `@theme` tokens: ink/mist/iris/coral/mint, display/sans fonts, `--ease-settle`, `fade-up`, `hero-in`, `kenburns`). Use `cx()` and existing primitives in `web/src/components/ui.tsx`; `lucide-react` icons; dark-only; respect `prefers-reduced-motion`.
- **Types/TS constraints**: `strict`, `noUnusedLocals`, `noUnusedParameters`, `noFallthroughCasesInSwitch`; `types: ["vite/client"]` (no Node types — `process`/`path` in `vite.config.ts` needs `@types/node`). No path aliases.
- **Player**: `components/Player.tsx` owns hls.js lifecycle/teardown, retries, embed iframe, mp4 tracks; `hlsProxyUrl(stream)` builds `/api/hls` params (`ref`, `org`, `q`).
- **Source scope**: `SourcePicker` (`components/SourcePicker.tsx`) sets the viewer's metadata source (`All sources`/`AniList`/`MyAnimeList`) via `loadSource`/`saveSource`; Home and Discover pass it as the catalog `providers` param.
- **A11y**: keep `aria-label`, `role="tablist"/"tab"/"switch"/"alert"/"search"/"radiogroup"`, focus-visible styles, `/` search shortcut.

### API envelope notes
- Unified responses keep partial failures in an `errors` field; per-provider endpoints return `{"error": ...}` with 400/404/502.
- Query params: `page` (default 1), `per_page` (default 12, clamped by `provider.PageOpts`), `providers=a,b` (comma list, sorted order), `title` for episode-thumbnail enrichment, `q` for HLS query relay.
- `/api/hls`: open proxy unless `HLS_ALLOWED_HOSTS` is set; playlists capped at 5 MiB and rewritten, segments capped by `HLS_MAX_SEGMENT_BYTES` (default 64 MiB), both served `Cache-Control: no-store`; per-IP throttle `HLS_CLIENT_RPS` (default 20); `HLS_TRUST_PROXY=1` trusts `X-Forwarded-For`; redirects revalidated against allowlist.
- `/api/user`: `GET` returns `{history, progress, autoplay, recents, source, watchlist}` and sets `kaze_uid`; `POST` accepts any subset of those fields (history ≤20, recents ≤6, source `""|"anilist"|"jikan"`, watchlist ≤100 deduped by `provider`+`animeId`, empty keys skipped); `DELETE` clears history/progress/recents/source/watchlist. Body limited to 1 MiB.
- Episode IDs are opaque per-provider pass-throughs; only `aniwatch` requires numeric/anime episode/server IDs; `anilist` needs numeric AniList IDs; `jikan` needs numeric MAL IDs.

## Important Files

| Path | Role |
|---|---|
| `cmd/server/main.go` | Entry point: `PORT` (8080); timeouts (ReadHeader 10s, Read 30s, Write 0 for streams, Idle 120s); SIGINT/SIGTERM graceful shutdown (10s). |
|`internal/api/api.go`|`New()` routes, provider map, unified search/catalog, handlers, embedded SPA (`//go:embed all:web/dist`; `index.html` fallback for non-`/assets/` paths, immutable 1y cache on `/assets/`), CORS/recover, `/api/hls`, catalog prewarm.|
|`internal/api/userdata.go`|In-memory per-viewer state keyed by `kaze_uid` cookie: `GET/POST/DELETE /api/user`, history/progress/autoplay/recents/catalog source/watchlist.|
| `internal/provider/provider.go` | `Provider` interface, normalized models, `PageOpts`, `Paginate`, `UpstreamError`. |
| `internal/aniwatch/aniwatch.go` + `provider.go` | WP REST/HTML scraping, embed resolvers (`ResolveSource`), AES-CBC megaplay.buzz decrypt, search/catalog fallbacks, `UserAgent` shared constant. |
| `internal/aniyan/aniyan.go` | `/data/*` API provider; delegates streams to `aniwatch.ResolveSource`. |
| `internal/miruro/miruro.go` + `fallback.go` | Catalog v1 + legacy, XOR/gzip decode, circuit breaker, AniList/cross-provider fallback. |
| `internal/reanime/reanime.go` | SvelteKit devalue `__data.json` parser, `/api/flix/...` servers, flixcloud embeds. |
|`internal/anilist/client.go` + `provider.go`|Shared GraphQL client (cache/singleflight/429) and metadata-only provider.|
|`internal/jikan/client.go` + `provider.go`|Shared Jikan REST v4 client (cache/singleflight/429/403) and metadata-only MyAnimeList provider.|
| `internal/cache/cache.go` | `Cache[T]` bounded TTL + `Group[T]` singleflight. |
| `internal/httpx/httpx.go` | `Limiter` (`UPSTREAM_RPS`, burst = rate), pooled `NewTransport` (HTTP/2, 64 idle / 16 per host, 90s idle, 25s response-header timeout), `Client(timeout)` wrapping the limiter. |
| `internal/hls/hls.go` | Playlist `Rewrite`, `ProxyURL`, `ParseQueryParams`. |
| `internal/titlematch/titlematch.go` | Title normalization/scoring/ranking (`GroupKey`/`LooseKey`/`Same` canonical and plural-insensitive dedupe keys; `Score` ≥ 50 = strict match; `PrefixScore` 45 last-resort prefix fallback for playback; `Rank`/`RankAny` and `MatchScore` alias-aware search/match ranking). |
| `web/vite.config.ts` | React + Tailwind plugins, `/api` proxy `:8080`, `outDir ../internal/api/web/dist`, `emptyOutDir`. |
| `web/src/index.css` | Tailwind v4 import + `@theme` tokens/animations. |
| `web/src/lib/api.ts` | Single backend client + `hlsProxyUrl`. |
|`web/src/pages/Watch.tsx`, `components/Player.tsx`|Playback orchestration, server fallback (≤4), progress/history persistence (via `/api/user`).|
|`web/src/pages/Discover.tsx`, `pages/Section.tsx`, `components/SourcePicker.tsx`|Catalog hub (rows → `/discover/:slug`) + per-section grid pages + metadata source scope picker (All / AniList / MyAnimeList).|
| `README.md` | Main docs (API, UI flow, provider quirks, IDs, env table, layout, limitations) — all 6 providers documented. |

## Runtime/Tooling Preferences

- **Go**: `go 1.26`, module `aniwatchproxy`, stdlib only, no `go.sum`. `internal/api/web/dist` must exist at compile time (`//go:embed all:web/dist`); it is gitignored — run the frontend build if missing.
- **Node**: unpinned in repo (no `.nvmrc`); Vite 8 requires Node `^20.19.0 || >=22.12.0`. **npm only** (`web/package-lock.json`, lockfile v3); no pnpm/yarn/bun.
- **Frontend stack**: React 19.3, react-router-dom 7.18, TypeScript 7.1, Vite 8.4, Tailwind 4.3, hls.js 1.7, lucide-react.
- **Env vars** (read via `os.Getenv`, defaults in code):
  - Core: `PORT` (8080)
  - HLS: `HLS_ALLOWED_HOSTS`, `HLS_MAX_SEGMENT_BYTES` (67108864), `HLS_CLIENT_RPS` (20), `HLS_TRUST_PROXY`
  - Upstream: `UPSTREAM_RPS` (8), `MIRURO_BASE` (`https://miruro.to`), `MIRURO_COOKIE`, `MIRURO_UA`, `ANIYAN_BASE` (`https://aniyan.to`), `ANIYAN_UA`, `REANIME_BASE` (`https://reanime.cz`), `REANIME_UA`, `ANILIST_BASE` (`https://graphql.anilist.co`), `JIKAN_BASE` (`https://api.jikan.moe/v4`)
- **Tooling gotchas**:
  - `web/tsconfig.tsbuildinfo` is tracked despite `noEmit`; avoid churn unless needed.
  - `.env` and `.env.*` are gitignored (so `.env.example` would be too unless force-added/negated); no `.env` loader exists.
  - Root `*.har` captures are gitignored local debugging artifacts; tests do not read them (fixtures are inline strings).
  - `.playwright-mcp/` and `.ruff_cache/` are untracked leftovers.
  - SPA loads Google Fonts externally (`web/index.html`); offline UI needs local font assets.
  - No debug instrumentation in normal request paths; add logging sparingly with stdlib `log`.

## Testing & QA

- **Go**: stdlib `testing` only; all unit-level with `httptest` servers/recorders — no live network. Run:
  ```bash
  go test ./...                                   # README-documented
  go test ./internal/aniwatch ./internal/api      # package-scoped
  go test ./internal/api -run TestIndexServed -v  # single test
  go test -race ./...                             # timing-sensitive tests may flake under load
  go test -cover ./...
  go test -bench=. -benchmem ./internal/cache     # BenchmarkCachePutAtCapacity
  ```
- **Conventions for new tests**:
  - Follow existing style: inline fixture constants (`animePageFixture`, `pageFixture`, `serversHTML`), helper constructors (`newTestProvider`, `mustURL`, `encodeCatalogForTest`, `encryptBuzzForTest`), fakes implementing interfaces (`fakeProvider`, `panickyProvider`, `fakeFB`). Use plain case loops (no `t.Run`, no `t.Parallel`).
  - Tests hit `httptest.NewServer` and override package globals/`t.Setenv`; restore with `defer` — tests within a package run sequentially.
  - Cache/timer tests use short TTLs (40–50ms) and sleeps; keep them cheap and don't add long waits.
  - `internal/api/api_test.go` `TestIndexServed` requires built `internal/api/web/dist/index.html` containing `id="root"`.
  - Cover new provider logic with inline fixtures for parsers/decoders/resolvers; for HTTP handlers use `httptest.NewRecorder()` against `api.New()` or the handler.
- **Coverage expectations**: none enforced (no target, no CI). `cmd/server` has no tests; notable gaps: `handleUnifiedCatalog`/`handleProviderCatalog`/`handleSearch`/`handleEpisodes`/`handleServers`/`handleStream`, `withCORS`, LFS client throttle env, provider `Catalog`/`Info` for aniyan/reanime/miruro, network resolvers in aniwatch. `internal/jikan` paths are covered (`provider_test.go`), and `/api/user` round-trip is covered by `TestUserStateRoundTrip` (watchlist dedupe/cap by `TestUserWatchlistRoundTrip`).
- **Frontend**: no tests, linter, or formatter configured. Typecheck is `tsc --noEmit` (via `npm run build`). Verify UI manually in a browser at `:5173` with the Go server on `:8080`; `web/src` has zero `*.test.*`/`*.spec.*` files.

### PR / change checklist (for assistants)
1. `gofmt -w .`, `go vet ./...`, `go test ./...` after Go edits.
2. `cd web && npm run build` after frontend edits (dist is gitignored; do not commit it).
3. Preserve provider fallback chains, `Source.Error` semantics, cache TTLs, and the no-cache rule for signed streams.
4. Update `README.md` when adding a provider or env var (provider table, IDs table, provider notes, env table, layout; keep `internal/api/api.go`, `web/src/lib/utils.ts`, and this file in sync).
5. Keep `kaze_uid` cookie / `/api/user` fields and `web/src/lib/storage.ts` in sync; no localStorage user-state keys.
6. Keep AGENTS.md synchronized with provider list, routes, pages, and env vars.
7. Keep Conventional Commit style for commits (observed history: `feat:`, `feat(web):`, `chore:` — e.g. `feat(miruro): add title-matched fallback`).
