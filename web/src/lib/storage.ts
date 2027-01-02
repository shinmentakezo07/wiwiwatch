import { isRecord, toEpisode, toUnifiedResult } from './validate'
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

const MAX_HISTORY = 20
const MAX_WATCHLIST = 100
const MAX_RECENTS = 6
const MAX_PROGRESS_ENTRIES = 1000
const KEEPALIVE_MAX_BYTES = 60_000

function pairKey(provider: string, id: string): string {
  return `${provider}\0${id}`
}

function sanitizeHistory(raw: unknown[]): HistoryEntry[] {
  const out: HistoryEntry[] = []
  for (const item of raw) {
    if (!isRecord(item)) continue
    if (typeof item.provider !== 'string' || typeof item.animeId !== 'string') continue
    if (typeof item.title !== 'string' || typeof item.episodeId !== 'string') continue
    if (typeof item.episodeNumber !== 'number' || !Number.isFinite(item.episodeNumber)) continue
    if (typeof item.progress !== 'number' || typeof item.duration !== 'number') continue
    if (typeof item.updatedAt !== 'number') continue
    const entry: HistoryEntry = {
      provider: item.provider,
      animeId: item.animeId,
      title: item.title,
      episodeId: item.episodeId,
      episodeNumber: item.episodeNumber,
      progress: item.progress,
      duration: item.duration,
      updatedAt: item.updatedAt,
    }
    if (typeof item.image === 'string') entry.image = item.image
    if (typeof item.episodeTitle === 'string') entry.episodeTitle = item.episodeTitle
    out.push(entry)
  }
  return out.slice(0, MAX_HISTORY)
}

function sanitizeProgress(raw: Record<string, unknown>): ProgressStore {
  const out: ProgressStore = {}
  for (const [provider, episodes] of Object.entries(raw)) {
    if (!isRecord(episodes)) continue
    const byEp: Record<string, [number, number]> = {}
    for (const [episodeId, value] of Object.entries(episodes)) {
      if (!Array.isArray(value) || value.length !== 2) continue
      const time = value[0]
      const duration = value[1]
      if (typeof time !== 'number' || typeof duration !== 'number') continue
      if (!Number.isFinite(time) || !Number.isFinite(duration)) continue
      byEp[episodeId] = [time, duration]
    }
    if (Object.keys(byEp).length > 0) out[provider] = byEp
  }
  return out
}

function sanitizeWatchlist(raw: unknown[]): WatchlistEntry[] {
  const out: WatchlistEntry[] = []
  const seen = new Set<string>()
  for (const item of raw) {
    if (!isRecord(item)) continue
    if (typeof item.provider !== 'string' || typeof item.animeId !== 'string') continue
    if (typeof item.title !== 'string') continue
    if (item.provider === '' || item.animeId === '') continue
    const key = pairKey(item.provider, item.animeId)
    if (seen.has(key)) continue
    seen.add(key)
    const entry: WatchlistEntry = {
      provider: item.provider,
      animeId: item.animeId,
      title: item.title,
    }
    if (typeof item.image === 'string') entry.image = item.image
    out.push(entry)
    if (out.length === MAX_WATCHLIST) break
  }
  return out
}

function sanitizeRecents(raw: unknown[]): string[] {
  return raw.filter((value): value is string => typeof value === 'string').slice(0, MAX_RECENTS)
}

const dirty = {
  history: false,
  progress: false,
  watchlist: false,
  autoplay: false,
  recents: false,
  source: false,
}
type DirtyKey = keyof typeof dirty
const FLUSH_KEYS: DirtyKey[] = ['history', 'progress', 'watchlist', 'autoplay', 'recents', 'source']

// Removals made before hydration settles are replayed against the server copy
// so a local delete never resurrects an entry fetched later.
const removedHistory = new Set<string>()
const removedProgress = new Set<string>()
const removedWatchlist = new Set<string>()

let progressOrder: string[] = []

function rebuildProgressOrder() {
  progressOrder = []
  for (const [provider, episodes] of Object.entries(state.progress)) {
    for (const episodeId of Object.keys(episodes)) {
      progressOrder.push(pairKey(provider, episodeId))
    }
  }
}

function trackProgress(provider: string, episodeId: string) {
  const key = pairKey(provider, episodeId)
  const idx = progressOrder.indexOf(key)
  if (idx !== -1) progressOrder.splice(idx, 1)
  progressOrder.push(key)
  while (progressOrder.length > MAX_PROGRESS_ENTRIES) {
    const oldest = progressOrder.shift()
    if (!oldest) break
    const sep = oldest.indexOf('\0')
    if (sep === -1) continue
    const prov = oldest.slice(0, sep)
    const epId = oldest.slice(sep + 1)
    const by = state.progress[prov]
    if (!by) continue
    delete by[epId]
    if (Object.keys(by).length === 0) delete state.progress[prov]
  }
}

function untrackProgress(provider: string, episodeId: string) {
  const idx = progressOrder.indexOf(pairKey(provider, episodeId))
  if (idx !== -1) progressOrder.splice(idx, 1)
}

function mergeHistory(server: HistoryEntry[]): HistoryEntry[] {
  const map = new Map<string, HistoryEntry>()
  for (const h of server) map.set(pairKey(h.provider, h.animeId), h)
  for (const h of state.history) map.set(pairKey(h.provider, h.animeId), h)
  for (const key of removedHistory) map.delete(key)
  return [...map.values()].sort((a, b) => b.updatedAt - a.updatedAt).slice(0, MAX_HISTORY)
}

function mergeProgress(server: ProgressStore): ProgressStore {
  const out: ProgressStore = {}
  for (const [provider, episodes] of Object.entries(server)) out[provider] = { ...episodes }
  for (const [provider, episodes] of Object.entries(state.progress)) {
    const target = (out[provider] ??= {})
    for (const [episodeId, value] of Object.entries(episodes)) target[episodeId] = value
  }
  for (const key of removedProgress) {
    const sep = key.indexOf('\0')
    if (sep === -1) continue
    const provider = key.slice(0, sep)
    const episodeId = key.slice(sep + 1)
    if (out[provider]) delete out[provider][episodeId]
  }
  return out
}

function mergeWatchlist(server: WatchlistEntry[]): WatchlistEntry[] {
  const out: WatchlistEntry[] = []
  const seen = new Set<string>()
  for (const entry of [...state.watchlist, ...server]) {
    const key = pairKey(entry.provider, entry.animeId)
    if (seen.has(key) || removedWatchlist.has(key)) continue
    seen.add(key)
    out.push(entry)
    if (out.length === MAX_WATCHLIST) break
  }
  return out
}

function mergeRecents(server: string[]): string[] {
  const out: string[] = []
  const seen = new Set<string>()
  for (const q of [...state.recents, ...server]) {
    const key = q.toLowerCase()
    if (seen.has(key)) continue
    seen.add(key)
    out.push(q)
    if (out.length === MAX_RECENTS) break
  }
  return out
}

let hydrated = false

const ready: Promise<void> = fetch('/api/user')
  .then((r) => (r.ok ? r.json() : null))
  .then((raw: unknown) => {
    if (!isRecord(raw)) return
    if (Array.isArray(raw.history)) {
      const serverHistory = sanitizeHistory(raw.history)
      state.history = dirty.history ? mergeHistory(serverHistory) : serverHistory
    }
    if (isRecord(raw.progress)) {
      const serverProgress = sanitizeProgress(raw.progress)
      state.progress = dirty.progress ? mergeProgress(serverProgress) : serverProgress
      rebuildProgressOrder()
    }
    if (Array.isArray(raw.watchlist)) {
      const serverWatchlist = sanitizeWatchlist(raw.watchlist)
      state.watchlist = dirty.watchlist ? mergeWatchlist(serverWatchlist) : serverWatchlist
    }
    if (typeof raw.autoplay === 'boolean' && !dirty.autoplay) state.autoplay = raw.autoplay
    if (Array.isArray(raw.recents)) {
      const serverRecents = sanitizeRecents(raw.recents)
      state.recents = dirty.recents ? mergeRecents(serverRecents) : serverRecents
    }
    if ((raw.source === '' || raw.source === 'anilist' || raw.source === 'jikan') && !dirty.source) {
      state.source = raw.source
    }
    removedHistory.clear()
    removedProgress.clear()
    removedWatchlist.clear()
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

let flushTimer: ReturnType<typeof setTimeout> | undefined
let inFlight = false
let pendingFlush = false
let retryDelay = 1000

function scheduleFlush(delay = 700) {
  if (flushTimer) clearTimeout(flushTimer)
  flushTimer = setTimeout(() => {
    flushTimer = undefined
    flush()
  }, delay)
}

function flush() {
  if (flushTimer) {
    clearTimeout(flushTimer)
    flushTimer = undefined
  }
  if (!hydrated) {
    // Never POST a partial pre-hydration mirror over the viewer's server state;
    // wait for GET /api/user so dirty fields can be merged first.
    if (!pendingFlush) {
      pendingFlush = true
      ready.then(() => {
        pendingFlush = false
        flush()
      })
    }
    return
  }
  if (inFlight) {
    pendingFlush = true
    return
  }
  const body: Partial<Record<DirtyKey, unknown>> = {}
  for (const k of FLUSH_KEYS) {
    if (dirty[k]) {
      dirty[k] = false
      body[k] = state[k]
    }
  }
  if (Object.keys(body).length === 0) return
  inFlight = true
  const payload = JSON.stringify(body)
  let bytes = payload.length
  try {
    bytes = new TextEncoder().encode(payload).length
  } catch {
    // Keep the character-count estimate if TextEncoder is unavailable.
  }
  let failed = false
  fetch('/api/user', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: payload,
    // Browsers cap keepalive request bodies (~64 KiB); larger payloads ride a
    // normal fetch so history/watchlist updates keep saving.
    keepalive: bytes <= KEEPALIVE_MAX_BYTES,
  })
    .then((res) => {
      if (!res.ok) throw new Error(`HTTP ${res.status}`)
      retryDelay = 1000
    })
    .catch(() => {
      failed = true
      for (const k of FLUSH_KEYS) if (k in body) dirty[k] = true
      const delay = retryDelay
      retryDelay = Math.min(retryDelay * 2, 30_000)
      scheduleFlush(delay)
    })
    .finally(() => {
      inFlight = false
      if (pendingFlush) {
        pendingFlush = false
        if (!failed) scheduleFlush(0)
      }
    })
}

if (typeof window !== 'undefined') {
  const flushOnHide = () => {
    if (flushTimer) {
      clearTimeout(flushTimer)
      flushTimer = undefined
    }
    flush()
  }
  window.addEventListener('pagehide', flushOnHide)
  document.addEventListener('visibilitychange', () => {
    if (document.visibilityState === 'hidden') flushOnHide()
  })
}

export function loadHistory(): HistoryEntry[] {
  return [...state.history].sort((a, b) => b.updatedAt - a.updatedAt)
}

export function upsertHistory(entry: HistoryEntry): void {
  const key = pairKey(entry.provider, entry.animeId)
  removedHistory.delete(key)
  const rest = state.history.filter(
    (h) => !(h.provider === entry.provider && h.animeId === entry.animeId),
  )
  state.history = [entry, ...rest].slice(0, MAX_HISTORY)
  dirty.history = true
  scheduleFlush()
}

export function removeHistory(provider: string, animeId: string): void {
  removedHistory.add(pairKey(provider, animeId))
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
  removedProgress.delete(pairKey(provider, episodeId))
  trackProgress(provider, episodeId)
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
  if (Object.keys(by).length === 0) delete state.progress[provider]
  untrackProgress(provider, episodeId)
  removedProgress.add(pairKey(provider, episodeId))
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
    MAX_RECENTS,
  )
  dirty.recents = true
  scheduleFlush()
  return [...state.recents]
}

export function inWatchlist(provider: string, animeId: string): boolean {
  return state.watchlist.some((w) => w.provider === provider && w.animeId === animeId)
}

// toggleWatchlist adds (newest first, deduped by provider+animeId, capped at
// 100) or removes an entry, returning true when it is now in the list.
export function toggleWatchlist(entry: WatchlistEntry): boolean {
  const key = pairKey(entry.provider, entry.animeId)
  const exists = inWatchlist(entry.provider, entry.animeId)
  if (exists) {
    state.watchlist = state.watchlist.filter(
      (w) => !(w.provider === entry.provider && w.animeId === entry.animeId),
    )
    removedWatchlist.add(key)
  } else {
    const clean: WatchlistEntry = {
      provider: entry.provider,
      animeId: entry.animeId,
      title: entry.title,
    }
    if (entry.image) clean.image = entry.image
    state.watchlist = [clean, ...state.watchlist].slice(0, MAX_WATCHLIST)
    removedWatchlist.delete(key)
  }
  dirty.watchlist = true
  scheduleFlush()
  return !exists
}

function read(storage: Storage, key: string): unknown {
  try {
    const raw = storage.getItem(key)
    return raw ? (JSON.parse(raw) as unknown) : null
  } catch {
    return null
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
  return toUnifiedResult(read(sessionStorage, `${ANIME_PREFIX}${provider}:${id}`))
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
  const raw = read(sessionStorage, `${WATCH_PREFIX}${key}`)
  if (!isRecord(raw)) return null
  const snapshot: WatchSnapshot = {}
  const item = toUnifiedResult(raw.item)
  if (item) snapshot.item = item
  const episode = toEpisode(raw.episode)
  if (episode) snapshot.episode = episode
  if (Array.isArray(raw.episodes)) {
    const episodes = raw.episodes
      .map(toEpisode)
      .filter((ep): ep is Episode => ep !== null)
    if (episodes.length > 0) snapshot.episodes = episodes
  }
  return snapshot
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
