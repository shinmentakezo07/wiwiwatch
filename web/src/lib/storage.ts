import type { Episode, UnifiedResult } from './types'

export interface HistoryEntry {
  provider: string
  animeId: string
  title: string
  image?: string
  episodeId: string
  episodeNumber: number
  episodeTitle?: string
  progress: number
  duration: number
  updatedAt: number
}

// Per-viewer state (history, progress, autoplay, recent searches) lives on the
// server, keyed by an anonymous cookie. This module keeps a local copy for
// synchronous reads and flushes mutations to POST /api/user, debounced — the
// browser stores nothing persistent. sessionStorage below is per-tab
// navigation handoff only, cleared when the tab closes.

type ProgressStore = Record<string, Record<string, [number, number]>>

export type CatalogSource = '' | 'anilist' | 'jikan'

export interface WatchlistEntry {
  provider: string
  animeId: string
  title: string
  image?: string
}

interface UserState {
  history: HistoryEntry[]
  progress: ProgressStore
  watchlist: WatchlistEntry[]
  autoplay: boolean
  recents: string[]
  source: CatalogSource
}

const state: UserState = {
  history: [],
  progress: {},
  watchlist: [],
  autoplay: true,
  recents: [],
  source: '',
}

let hydrated = false
const ready: Promise<void> = fetch('/api/user')
  .then((r) => (r.ok ? r.json() : null))
  .then((u: UserState | null) => {
    if (!u) return
    if (Array.isArray(u.history)) state.history = u.history
    if (u.progress && typeof u.progress === 'object') state.progress = u.progress
    if (Array.isArray(u.watchlist)) state.watchlist = u.watchlist
    if (typeof u.autoplay === 'boolean') state.autoplay = u.autoplay
    if (Array.isArray(u.recents)) state.recents = u.recents
    if (u.source === 'anilist' || u.source === 'jikan') state.source = u.source
  })
  .catch(() => {
    // Server unreachable — reads return local defaults until it comes back.
  })
  .finally(() => {
    hydrated = true
  })

// userReady resolves once the first /api/user fetch has settled; consumers
// re-read the store after it so a hard load still shows saved state.
export function userReady(): Promise<void> {
  return ready
}

export function isUserReady(): boolean {
  return hydrated
}

const dirty = {
  history: false,
  progress: false,
  watchlist: false,
  autoplay: false,
  recents: false,
  source: false,
}
let flushTimer: ReturnType<typeof setTimeout> | undefined

function scheduleFlush() {
  if (flushTimer) clearTimeout(flushTimer)
  flushTimer = setTimeout(flush, 700)
}

function flush() {
  flushTimer = undefined
  const body: Record<string, unknown> = {}
  const keys = ['history', 'progress', 'watchlist', 'autoplay', 'recents', 'source'] as const
  for (const k of keys) {
    if (dirty[k]) {
      dirty[k] = false
      body[k] = state[k]
    }
  }
  if (Object.keys(body).length === 0) return
  fetch('/api/user', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(body),
    keepalive: true,
  }).catch(() => {
    // Best effort: re-mark what failed so the next mutation retries it.
    for (const k of keys) if (k in body) dirty[k] = true
  })
}

export function loadHistory(): HistoryEntry[] {
  return [...state.history].sort((a, b) => b.updatedAt - a.updatedAt)
}

export function upsertHistory(entry: HistoryEntry): void {
  const rest = state.history.filter(
    (h) => !(h.provider === entry.provider && h.animeId === entry.animeId),
  )
  state.history = [entry, ...rest].slice(0, 20)
  dirty.history = true
  scheduleFlush()
}

export function removeHistory(provider: string, animeId: string): void {
  state.history = state.history.filter(
    (h) => !(h.provider === provider && h.animeId === animeId),
  )
  dirty.history = true
  scheduleFlush()
}

export function getProgress(
  provider: string,
  episodeId: string,
): { time: number; duration: number } | null {
  const p = state.progress[provider]?.[episodeId]
  return p ? { time: p[0], duration: p[1] } : null
}

// A manually marked "watched" episode is stored as [1, 1]: 100% complete, but
// time <= 5s so Watch/Player never seeks to the end on playback. The sidebar
// progress map ignores <=5s entries, so expose the marker as a completed
// position there — both consumers only use it for percentage display.
const WATCHED_MARK: [number, number] = [1, 1]

function isWatchedMark(p: { time: number; duration: number }): boolean {
  return p.time === WATCHED_MARK[0] && p.duration === WATCHED_MARK[1]
}

// loadProgressMap reads every stored episode position for one provider in a
// single pass so pages with 1000+ episodes don't loop storage per episode.
export function loadProgressMap(provider: string): Map<string, { time: number; duration: number }> {
  const map = new Map<string, { time: number; duration: number }>()
  const by = state.progress[provider]
  if (by) {
    for (const id in by) {
      const time = by[id][0]
      const duration = by[id][1]
      map.set(id, isWatchedMark({ time, duration }) ? { time: 6, duration: 6 } : { time, duration })
    }
  }
  return map
}

export function saveProgress(
  provider: string,
  episodeId: string,
  time: number,
  duration: number,
): void {
  ;(state.progress[provider] ??= {})[episodeId] = [time, duration]
  dirty.progress = true
  scheduleFlush()
}

export function markWatched(provider: string, episodeId: string): void {
  saveProgress(provider, episodeId, WATCHED_MARK[0], WATCHED_MARK[1])
}

export function clearProgress(provider: string, episodeId: string): void {
  const by = state.progress[provider]
  if (!by || !(episodeId in by)) return
  delete by[episodeId]
  dirty.progress = true
  scheduleFlush()
}

export function loadAutoplayNext(): boolean {
  return state.autoplay
}

export function saveAutoplayNext(on: boolean): void {
  state.autoplay = on
  dirty.autoplay = true
  scheduleFlush()
}

export function loadRecents(): string[] {
  return [...state.recents]
}

export function loadSource(): CatalogSource {
  return state.source
}

export function saveSource(source: CatalogSource): void {
  state.source = source
  dirty.source = true
  scheduleFlush()
}

export function rememberSearch(q: string): string[] {
  state.recents = [q, ...state.recents.filter((x) => x.toLowerCase() !== q.toLowerCase())].slice(
    0,
    6,
  )
  dirty.recents = true
  scheduleFlush()
  return [...state.recents]
}

export function loadWatchlist(): WatchlistEntry[] {
  return [...state.watchlist]
}

export function inWatchlist(provider: string, animeId: string): boolean {
  return state.watchlist.some((w) => w.provider === provider && w.animeId === animeId)
}

// toggleWatchlist adds (newest first, deduped by provider+animeId, capped at
// 100) or removes an entry, returning true when it is now in the list.
export function toggleWatchlist(entry: WatchlistEntry): boolean {
  const exists = inWatchlist(entry.provider, entry.animeId)
  if (exists) {
    state.watchlist = state.watchlist.filter(
      (w) => !(w.provider === entry.provider && w.animeId === entry.animeId),
    )
  } else {
    const clean: WatchlistEntry = {
      provider: entry.provider,
      animeId: entry.animeId,
      title: entry.title,
    }
    if (entry.image) clean.image = entry.image
    state.watchlist = [clean, ...state.watchlist].slice(0, 100)
  }
  dirty.watchlist = true
  scheduleFlush()
  return !exists
}

function read<T>(storage: Storage, key: string, fallback: T): T {
  try {
    const raw = storage.getItem(key)
    return raw ? (JSON.parse(raw) as T) : fallback
  } catch {
    return fallback
  }
}

function write(storage: Storage, key: string, value: unknown): void {
  try {
    storage.setItem(key, JSON.stringify(value))
  } catch {
    // Storage blocked — navigation handoff is a convenience, never required.
  }
}

const ANIME_PREFIX = 'kaze.anime.v1.'
const WATCH_PREFIX = 'kaze.watch.v1.'

export function saveAnimeMeta(provider: string, id: string, item: UnifiedResult): void {
  write(sessionStorage, `${ANIME_PREFIX}${provider}:${id}`, item)
}

export function loadAnimeMeta(provider: string, id: string): UnifiedResult | null {
  return read<UnifiedResult | null>(sessionStorage, `${ANIME_PREFIX}${provider}:${id}`, null)
}

export interface WatchSnapshot {
  item?: UnifiedResult
  episode?: Episode
  episodes?: Episode[]
}

export function saveWatchSnapshot(key: string, snapshot: WatchSnapshot): void {
  write(sessionStorage, `${WATCH_PREFIX}${key}`, snapshot)
}

export function loadWatchSnapshot(key: string): WatchSnapshot | null {
  return read<WatchSnapshot | null>(sessionStorage, `${WATCH_PREFIX}${key}`, null)
}

// historyToItem rebuilds enough catalog metadata to open the detail/watch
// views directly from a continue-watching entry.
export function historyToItem(entry: HistoryEntry): UnifiedResult {
  return {
    title: entry.title,
    normalizedTitle: entry.title.toLowerCase(),
    image: entry.image,
    providers: {
      [entry.provider]: {
        id: entry.animeId,
        title: entry.title,
        image: entry.image,
      },
    },
  }
}

export function historyToEpisode(entry: HistoryEntry): Episode {
  return {
    id: entry.episodeId,
    number: entry.episodeNumber,
    title: entry.episodeTitle || `Episode ${entry.episodeNumber}`,
  }
}
