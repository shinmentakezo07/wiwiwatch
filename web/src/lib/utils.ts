import type { SearchResult, UnifiedResult } from './types'

export function cx(...parts: Array<string | false | null | undefined>): string {
  return parts.filter(Boolean).join(' ')
}

// Preferred provider order for tabs and default playback source.
// anilist is metadata-only (catalog/search/posters), so it sorts last for playback.
export const PROVIDER_ORDER = ['aniyan', 'aniwatch', 'miruro', 'reanime', 'anilist']

// Metadata-only providers: search/catalog/episode data, never playable servers.
// They must not be offered as watch sources.
export const DATA_PROVIDERS = ['anilist', 'jikan']

// Backend providers kept out of the UI (jikan/MyAnimeList metadata is only
// used server-side to enrich merged results).
export const HIDDEN_PROVIDERS = ['jikan']

export function isHiddenProvider(name: string): boolean {
  return HIDDEN_PROVIDERS.includes(name)
}

// Providers that can resolve playback, in the order sources are offered.
export const STREAMING_PROVIDERS = PROVIDER_ORDER.filter((p) => !DATA_PROVIDERS.includes(p))

export function isDataProvider(name: string): boolean {
  return DATA_PROVIDERS.includes(name)
}

export function isKnownProvider(name: string): boolean {
  return PROVIDER_ORDER.includes(name)
}

export function orderedProviders(names: Iterable<string>): string[] {
  return Array.from(new Set(names)).sort((a, b) => {
    const ia = PROVIDER_ORDER.indexOf(a)
    const ib = PROVIDER_ORDER.indexOf(b)
    if (ia !== -1 && ib !== -1) return ia - ib
    if (ia !== -1) return -1
    if (ib !== -1) return 1
    return a.localeCompare(b)
  })
}

export interface ProviderMeta {
  label: string
  dot: string
  chip: string
}

const PROVIDER_META: Record<string, ProviderMeta> = {
  aniwatch: {
    label: 'Aniwatch',
    dot: 'bg-sky-400',
    chip: 'bg-white/10 text-mist-200 ring-white/20',
  },
  aniyan: {
    label: 'Aniyan',
    dot: 'bg-amber-300',
    chip: 'bg-white/15 text-white ring-white/25',
  },
  miruro: {
    label: 'Miruro',
    dot: 'bg-fuchsia-400',
    chip: 'bg-white/[0.07] text-mist-300 ring-white/15',
  },
  reanime: {
    label: 'Reanime',
    dot: 'bg-rose-400',
    chip: 'bg-white/[0.05] text-mist-400 ring-white/10',
  },
  anilist: {
    label: 'AniList',
    dot: 'bg-blue-400',
    chip: 'bg-white/[0.05] text-mist-400 ring-white/10',
  },
}

export function providerMeta(name: string): ProviderMeta {
  return (
    PROVIDER_META[name] ?? {
      label: name.charAt(0).toUpperCase() + name.slice(1),
      dot: 'bg-mist-400',
      chip: 'bg-white/5 text-mist-300 ring-white/10',
    }
  )
}

// primaryProvider picks the provider a card opens by default — always a
// streaming provider when one carries the title; data providers are a last
// resort (the detail page then re-resolves to a streaming source).
export function primaryProvider(
  item: UnifiedResult,
): { provider: string; result: SearchResult } | null {
  const names = orderedProviders(Object.keys(item.providers))
  const provider =
    names.find((n) => !isDataProvider(n) && item.providers[n]) ??
    names.find((n) => item.providers[n])
  if (!provider) return null
  return { provider, result: item.providers[provider] }
}

export function formatStatus(status?: string): string {
  if (!status) return ''
  return status.replace(/_/g, ' ').toLowerCase()
}

const NAMED_ENTITIES: Record<string, string> = {
  amp: '&',
  lt: '<',
  gt: '>',
  quot: '"',
  apos: "'",
  nbsp: ' ',
}

// decodeEntities turns provider-supplied HTML entities (&#39;, &amp;, …) into
// plain characters without interpreting any markup.
export function decodeEntities(text: string): string {
  if (!text.includes('&')) return text
  return text.replace(/&(#x?[0-9a-fA-F]+|[a-zA-Z]+);/g, (match, code: string) => {
    if (code[0] === '#') {
      const hex = code[1]?.toLowerCase() === 'x'
      const n = hex ? parseInt(code.slice(2), 16) : parseInt(code.slice(1), 10)
      return Number.isFinite(n) && n > 0 && n <= 0x10ffff ? String.fromCodePoint(n) : match
    }
    return NAMED_ENTITIES[code.toLowerCase()] ?? match
  })
}

export function plainText(text: string): string {
  return decodeEntities(text)
    .replace(/<[^>]*>/g, ' ')
    .replace(/\s+/g, ' ')
    .trim()
}

// isRetryableError is false for circuit-breaker messages that will keep
// failing until the server-side cool-down expires.
export function isRetryableError(message: string): boolean {
  return !/retrying in a few minutes|circuit breaker|marked unreachable/i.test(message)
}

export function mergeErrors(
  list: Array<Record<string, string> | undefined>,
): Record<string, string> {
  const out: Record<string, string> = {}
  for (const errors of list) {
    if (!errors) continue
    for (const [name, message] of Object.entries(errors)) {
      if (!(name in out)) out[name] = message
    }
  }
  return out
}

export function errorSummary(errors?: Record<string, string>): string {
  if (!errors) return ''
  return Object.entries(errors)
    // Upstream messages often already carry the provider name; don't double it.
    .map(([name, msg]) => (msg.startsWith(`${name}:`) ? msg : `${name}: ${msg}`))
    .join(' · ')
}
