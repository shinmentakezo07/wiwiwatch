import { api } from './api'
import { historyToItem, loadHistory } from './storage'
import type { UnifiedResult } from './types'

// hydrateItem resolves metadata for a direct/pasted detail or watch URL that
// arrived without router state: first the viewer's history entry, then an
// exact-id search on the provider, and for numeric miruro ids (AniList ids the
// provider resolves itself) the AniList metadata for that id.
export async function hydrateItem(
  provider: string,
  animeId: string,
  signal?: AbortSignal,
): Promise<UnifiedResult | null> {
  const entry = loadHistory().find(
    (h) => h.provider === provider && h.animeId === animeId,
  )
  if (entry) return historyToItem(entry)

  const res = await api.search({ q: animeId, providers: provider }, signal)
  const hit = res.results.find((r) => r.providers[provider]?.id === animeId)
  if (hit) {
    const result = hit.providers[provider]
    return { ...hit, providers: { [provider]: result } }
  }

  if (provider === 'miruro' && /^\d+$/.test(animeId)) {
    const meta = await api.search({ q: animeId, providers: 'anilist' }, signal)
    const anilist = meta.results.find((r) => r.providers.anilist?.id === animeId)
    if (anilist) {
      return {
        ...anilist,
        providers: {
          ...anilist.providers,
          miruro: {
            id: animeId,
            title: anilist.title,
            image: anilist.image,
            format: anilist.format,
            status: anilist.status,
            year: anilist.year,
            episodes: anilist.episodes,
            description: anilist.description,
            genres: anilist.genres,
          },
        },
      }
    }
  }

  return null
}

// usableItem ignores an item whose title is still the raw provider id (a
// fallback snapshot from an earlier unhydrated visit) so hydration can replace
// it with real metadata.
export function usableItem(
  item: UnifiedResult | null | undefined,
  animeId: string,
): UnifiedResult | undefined {
  if (!item) return undefined
  if (item.title.trim() !== '' && item.title !== animeId) return item
  return undefined
}
