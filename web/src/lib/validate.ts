import type { Episode, SearchResult, UnifiedResult } from './types'
import { isHiddenProvider } from './utils'

export function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value)
}

function isSearchResult(value: unknown): value is SearchResult {
  return isRecord(value) && typeof value.id === 'string' && typeof value.title === 'string'
}

// toUnifiedResult validates the minimal shape the UI relies on and drops
// malformed provider entries so bad payloads fail with a readable error or
// empty state instead of crashing render.
export function toUnifiedResult(value: unknown): UnifiedResult | null {
  if (!isRecord(value) || typeof value.title !== 'string') return null
  if (!isRecord(value.providers)) return null
  const providers: Record<string, SearchResult> = {}
  for (const [name, raw] of Object.entries(value.providers)) {
    if (isHiddenProvider(name)) continue
    if (isSearchResult(raw)) providers[name] = raw
  }
  if (Object.keys(providers).length === 0) return null
  const out: UnifiedResult = {
    title: value.title,
    normalizedTitle:
      typeof value.normalizedTitle === 'string'
        ? value.normalizedTitle
        : value.title.toLowerCase(),
    providers,
  }
  if (typeof value.image === 'string') out.image = value.image
  if (typeof value.format === 'string') out.format = value.format
  if (typeof value.status === 'string') out.status = value.status
  if (typeof value.year === 'number') out.year = value.year
  if (typeof value.episodes === 'number') out.episodes = value.episodes
  if (typeof value.description === 'string') out.description = value.description
  if (Array.isArray(value.genres)) {
    const genres = value.genres.filter((g): g is string => typeof g === 'string')
    if (genres.length > 0) out.genres = genres
  }
  return out
}

export function toEpisode(value: unknown): Episode | null {
  if (!isRecord(value) || typeof value.id !== 'string') return null
  const out: Episode = {
    id: value.id,
    number:
      typeof value.number === 'number' && Number.isFinite(value.number) ? value.number : 0,
    title: typeof value.title === 'string' ? value.title : '',
  }
  if (typeof value.url === 'string') out.url = value.url
  if (typeof value.image === 'string') out.image = value.image
  return out
}
