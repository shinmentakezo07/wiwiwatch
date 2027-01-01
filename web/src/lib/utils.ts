import type { SearchResult, UnifiedResult } from './types'

export function cx(...parts: Array<string | false | null | undefined>): string {
  return parts.filter(Boolean).join(' ')
}

// Preferred provider order for tabs and default playback source.
export const PROVIDER_ORDER = ['aniyan', 'aniwatch', 'miruro', 'reanime']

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
    dot: 'bg-coral-500',
    chip: 'bg-coral-500/15 text-coral-300 ring-coral-500/25',
  },
  aniyan: {
    label: 'Aniyan',
    dot: 'bg-mint-400',
    chip: 'bg-mint-400/15 text-mint-300 ring-mint-400/25',
  },
  miruro: {
    label: 'Miruro',
    dot: 'bg-iris-400',
    chip: 'bg-iris-400/15 text-iris-300 ring-iris-400/25',
  },
  reanime: {
    label: 'Reanime',
    dot: 'bg-amber-400',
    chip: 'bg-amber-400/15 text-amber-300 ring-amber-400/25',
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

// primaryProvider picks the provider a card opens by default.
export function primaryProvider(
  item: UnifiedResult,
): { provider: string; result: SearchResult } | null {
  const names = orderedProviders(Object.keys(item.providers))
  const provider = names.find((n) => item.providers[n])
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

export function clampText(text: string, max: number): string {
  const flat = plainText(text)
  return flat.length > max ? `${flat.slice(0, max - 1)}…` : flat
}

export function errorSummary(errors?: Record<string, string>): string {
  if (!errors) return ''
  return Object.entries(errors)
    .map(([name, msg]) => `${name}: ${msg}`)
    .join(' · ')
}
