# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

Read @AGENTS.md first — it is the canonical operating guide for this repo (build/test commands, architecture, provider fallback chains, code conventions, testing style, env vars, PR checklist). This file only adds what AGENTS.md does not yet cover.

## Quick reference (details in AGENTS.md)

```bash
go run ./cmd/server            # PORT env, default 8080
go test ./...                  # full suite; single test: go test ./internal/api -run TestName -v
gofmt -w . && go vet ./...
cd web && npm run build        # tsc --noEmit && vite build → internal/api/web/dist (always rebuild before go build)
```

## Episode thumbnails (unified across providers)

- `provider.Episode.Image` (json `image,omitempty`) is an optional per-episode thumbnail.
- Only AniList populates it natively (`streamingEpisodes.thumbnail` in `internal/anilist/provider.go`).
- The gateway merges AniList thumbnails into **every** streaming provider's episode list: `GET /api/{provider}/episodes/{id}?title=<show title>` triggers `enrichThumbnails` in `internal/api/api.go` — title-match AniList (`titlematch.Score >= 50`, `PrefixScore >= 45` fallback), fetch its episode images once, merge by episode number. Cached per normalized title 10 min (misses cached too); enrichment failures are silent and never affect the episode list or its HTTP status.
- The SPA sends `title` with every episodes fetch (`web/src/lib/api.ts`, `AnimeDetail.tsx`, `Watch.tsx`); `EpisodeTile`/`EpisodeRow` in AnimeDetail render it with per-episode broken-image fallback.

## Docs policy

`README.md` is the human-facing canonical doc; `AGENTS.md` is the assistant-facing one. Any change to routes, providers, env vars, or endpoint behavior must update both (plus `web/src/lib/utils.ts` provider metadata when providers change).
