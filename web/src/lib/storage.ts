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

const HISTORY_KEY = 'kaze.history.v1'
const PROGRESS_PREFIX = 'kaze.progress.v1.'
const AUTOPLAY_KEY = 'kaze.autoplayNext.v1'
const ANIME_PREFIX = 'kaze.anime.v1.'
const WATCH_PREFIX = 'kaze.watch.v1.'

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
    // Storage full or blocked — history is a convenience, never required.
  }
}

export function loadHistory(): HistoryEntry[] {
  return read<HistoryEntry[]>(localStorage, HISTORY_KEY, []).sort(
    (a, b) => b.updatedAt - a.updatedAt,
  )
}

export function upsertHistory(entry: HistoryEntry): void {
  const rest = loadHistory().filter(
    (h) => !(h.provider === entry.provider && h.animeId === entry.animeId),
  )
  write(localStorage, HISTORY_KEY, [entry, ...rest].slice(0, 20))
}

export function removeHistory(provider: string, animeId: string): void {
  write(
    localStorage,
    HISTORY_KEY,
    loadHistory().filter((h) => !(h.provider === provider && h.animeId === animeId)),
  )
}

export function getProgress(
  provider: string,
  episodeId: string,
): { time: number; duration: number } | null {
  return read<{ time: number; duration: number } | null>(
    localStorage,
    `${PROGRESS_PREFIX}${provider}:${episodeId}`,
    null,
  )
}

// loadProgressMap reads every stored episode position for one provider in a
// single pass so pages with 1000+ episodes don't parse storage per episode.
export function loadProgressMap(provider: string): Map<string, { time: number; duration: number }> {
  const prefix = `${PROGRESS_PREFIX}${provider}:`
  const map = new Map<string, { time: number; duration: number }>()
  try {
    for (let i = 0; i < localStorage.length; i++) {
      const key = localStorage.key(i)
      if (!key?.startsWith(prefix)) continue
      const value = read<{ time: number; duration: number } | null>(localStorage, key, null)
      if (value) map.set(key.slice(prefix.length), value)
    }
  } catch {
    // Storage blocked — nothing to show.
  }
  return map
}

export function saveProgress(
  provider: string,
  episodeId: string,
  time: number,
  duration: number,
): void {
  write(localStorage, `${PROGRESS_PREFIX}${provider}:${episodeId}`, { time, duration })
}

export function loadAutoplayNext(): boolean {
  return read<boolean>(localStorage, AUTOPLAY_KEY, true)
}

export function saveAutoplayNext(on: boolean): void {
  write(localStorage, AUTOPLAY_KEY, on)
}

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
