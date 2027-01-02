import type { UnifiedResult } from './types'

// normalizeTitle trims, folds diacritics, lowercases and strips
// non-alphanumerics so title comparisons ignore casing, accents and
// punctuation while keeping non-Latin scripts intact.
export function normalizeTitle(title: string): string {
  return title
    .trim()
    .normalize('NFKD')
    .replace(/\p{M}+/gu, '')
    .toLowerCase()
    .replace(/[^\p{L}\p{N}]+/gu, '')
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
  normalizedTitle?: string
  aliases?: string[]
  genres?: string[]
}

// rankRelated returns the candidates closest to the current title. Candidates
// are excluded when any of their titles/normalized titles/provider titles
// matches the current title, its normalized title or one of its aliases.
// Titles are deduped by normalizedTitle (first matching occurrence wins). With
// genres on the current title, only candidates sharing at least one genre are
// kept and sorted by shared-genre count (ties keep pool order); without
// genres, the pool order is the fallback ranking.
export function rankRelated(
  current: RelatedSubject,
  candidates: UnifiedResult[],
  limit = 12,
): UnifiedResult[] {
  const currentKeys = new Set<string>()
  const addCurrentKey = (value?: string) => {
    if (!value) return
    const key = normalizeTitle(value)
    if (key) currentKeys.add(key)
  }
  addCurrentKey(current.title)
  addCurrentKey(current.normalizedTitle)
  for (const alias of current.aliases ?? []) addCurrentKey(alias)
  const currentGenres = genreSet(current.genres)
  const seen = new Set<string>()
  const scored: { item: UnifiedResult; shared: number; order: number }[] = []

  candidates.forEach((candidate, order) => {
    const titleKey = normalizeTitle(candidate.title)
    const normalizedKey = normalizeTitle(candidate.normalizedTitle ?? '')
    const candidateKeys = [titleKey, normalizedKey]
    for (const provider of Object.values(candidate.providers ?? {})) {
      candidateKeys.push(normalizeTitle(provider.title))
    }
    if (currentKeys.size > 0 && candidateKeys.some((key) => key && currentKeys.has(key))) return
    const dedupeKey = normalizedKey || titleKey
    if (!dedupeKey || seen.has(dedupeKey)) return

    let shared = 0
    if (currentGenres.size > 0) {
      const candidateGenres = genreSet(candidate.genres)
      for (const genre of candidateGenres) {
        if (currentGenres.has(genre)) shared++
      }
      if (shared === 0) return
    }
    seen.add(dedupeKey)
    scored.push({ item: candidate, shared, order })
  })

  if (currentGenres.size > 0) {
    scored.sort((a, b) => b.shared - a.shared || a.order - b.order)
  }
  return scored.slice(0, Math.max(0, limit)).map((entry) => entry.item)
}
