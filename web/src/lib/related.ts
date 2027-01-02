import type { UnifiedResult } from './types'

// normalizeTitle trims, lowercases and strips non-alphanumerics so title
// comparisons ignore casing and punctuation.
export function normalizeTitle(title: string): string {
  return title.trim().toLowerCase().replace(/[^a-z0-9]+/g, '')
}

function genreSet(genres?: string[]): Set<string> {
  const out = new Set<string>()
  for (const genre of genres ?? []) {
    const key = genre.trim().toLowerCase()
    if (key) out.add(key)
  }
  return out
}

export interface RelatedSubject {
  title: string
  genres?: string[]
}

// rankRelated returns the candidates closest to the current title. Titles are
// matched by normalized title/normalizedTitle and deduped by normalizedTitle
// (first occurrence wins). With genres on the current title, only candidates
// sharing at least one genre are kept and sorted by shared-genre count (ties
// keep pool order); without genres, the pool order is the fallback ranking.
export function rankRelated(
  current: RelatedSubject,
  candidates: UnifiedResult[],
  limit = 12,
): UnifiedResult[] {
  const currentKey = normalizeTitle(current.title)
  const currentGenres = genreSet(current.genres)
  const seen = new Set<string>()
  const scored: { item: UnifiedResult; shared: number; order: number }[] = []

  candidates.forEach((candidate, order) => {
    const titleKey = normalizeTitle(candidate.title)
    const normalizedKey = normalizeTitle(candidate.normalizedTitle ?? '')
    if (currentKey && (titleKey === currentKey || normalizedKey === currentKey)) return
    const dedupeKey = normalizedKey || titleKey
    if (!dedupeKey || seen.has(dedupeKey)) return
    seen.add(dedupeKey)

    let shared = 0
    if (currentGenres.size > 0) {
      const candidateGenres = genreSet(candidate.genres)
      for (const genre of candidateGenres) {
        if (currentGenres.has(genre)) shared++
      }
      if (shared === 0) return
    }
    scored.push({ item: candidate, shared, order })
  })

  if (currentGenres.size > 0) {
    scored.sort((a, b) => b.shared - a.shared || a.order - b.order)
  }
  return scored.slice(0, Math.max(0, limit)).map((entry) => entry.item)
}
