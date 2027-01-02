import { useEffect, useMemo, useState } from 'react'
import { Link } from 'react-router-dom'
import { Sparkles } from 'lucide-react'
import { api } from '../lib/api'
import { normalizeTitle, rankRelated } from '../lib/related'
import { saveAnimeMeta } from '../lib/storage'
import type { UnifiedResult } from '../lib/types'
import { primaryProvider } from '../lib/utils'
import { Poster } from './AnimeCard'
import { Badge } from './ui'

const LIMIT = 12
const SKELETON_COUNT = 6
const RAIL_SECTION = 'popular'
const RAIL_PROVIDER = 'anilist'
const PER_PAGE = 50
const POOL_TTL_MS = 10 * 60 * 1000

// The popular pool request does not depend on the current title, so one
// shared promise (with a TTL) serves every detail page. The promise is not
// tied to any component's AbortSignal — callers ignore stale results with
// their own active flag, so StrictMode cleanup never aborts a shared request.
let poolCache: { at: number; promise: Promise<UnifiedResult[]> } | null = null

function loadPool(): Promise<UnifiedResult[]> {
  const now = Date.now()
  if (poolCache && now - poolCache.at < POOL_TTL_MS) return poolCache.promise
  const entry: { at: number; promise: Promise<UnifiedResult[]> } = {
    at: now,
    promise: Promise.resolve([]),
  }
  entry.promise = api
    .catalog(RAIL_SECTION, { page: 1, perPage: PER_PAGE, providers: RAIL_PROVIDER })
    .then((page) => page.results)
    .catch((err: unknown) => {
      if (poolCache === entry) poolCache = null
      throw err
    })
  poolCache = entry
  return entry.promise
}

// RelatedTitles renders a "More like this" rail ranked from the AniList
// popular catalog. It renders nothing when there is no current title, no
// genre to match on, the pool fails to load, or no candidate shares a genre.
export function RelatedTitles({
  item,
  genres,
}: {
  item: UnifiedResult | null
  genres?: string[]
}) {
  const title = item?.title?.trim() ?? ''
  const key = normalizeTitle(title)
  const effectiveGenres = genres?.length ? genres : item?.genres
  const hasGenres = Boolean(effectiveGenres && effectiveGenres.length > 0)
  const [pool, setPool] = useState<{ key: string; items: UnifiedResult[] | null } | null>(null)

  useEffect(() => {
    if (!key || !hasGenres) return
    let active = true
    loadPool()
      .then((results) => {
        if (active) setPool({ key, items: results })
      })
      .catch(() => {
        if (active) setPool({ key, items: null })
      })
    return () => {
      active = false
    }
  }, [key, hasGenres])

  const settled = pool?.key === key
  const related = useMemo(() => {
    if (!item || !key || !settled || !pool?.items || !effectiveGenres?.length) return []
    const aliases = Object.values(item.providers).map((provider) => provider.title)
    return rankRelated(
      {
        title: item.title,
        normalizedTitle: item.normalizedTitle,
        aliases,
        genres: effectiveGenres,
      },
      pool.items,
      LIMIT,
    )
  }, [item, effectiveGenres, key, settled, pool])

  const cards = useMemo(
    () =>
      related.flatMap((entry) => {
        const target = primaryProvider(entry)
        return target ? [{ entry, target }] : []
      }),
    [related],
  )

  if (!item || !title || !key || !hasGenres) return null

  if (settled && cards.length === 0) return null

  return (
    <section
      aria-label="More like this"
      className="mt-8 animate-fade-up overflow-hidden rounded-3xl bg-white/[0.03] p-4 shadow-2xl shadow-black/20 ring-1 ring-white/5 sm:p-6"
    >
      <div className="flex items-center gap-3">
        <span className="h-5 w-1 rounded-full bg-iris-400" />
        <h2 className="flex items-center gap-2 font-display text-xl font-bold uppercase tracking-[0.08em] text-white">
          <Sparkles className="h-4 w-4 text-iris-300" />
          More like this
        </h2>
      </div>

      {!settled ? (
        <div className="mt-4 flex gap-3 overflow-hidden sm:gap-4" aria-hidden>
          {Array.from({ length: SKELETON_COUNT }).map((_, i) => (
            <div key={i} className="w-[150px] shrink-0 sm:w-[160px] md:w-[170px]">
              <div className="skeleton aspect-[2/3] rounded-2xl" />
              <div className="skeleton mt-2.5 h-4 w-4/5 rounded-full" />
              <div className="skeleton mt-2 h-3 w-2/5 rounded-full" />
            </div>
          ))}
        </div>
      ) : (
        <ul className="no-scrollbar -mx-1 mt-4 flex snap-x snap-mandatory gap-3 overflow-x-auto px-1 pb-2 sm:gap-4">
          {cards.map(({ entry, target }, i) => (
            <li
              key={entry.normalizedTitle || entry.title}
              className="w-[150px] shrink-0 snap-start animate-fade-up sm:w-[160px] md:w-[170px]"
              style={{ animationDelay: `${Math.min(i, 9) * 40}ms` }}
            >
              <Link
                to={`/anime/${encodeURIComponent(target.provider)}/${encodeURIComponent(target.result.id)}`}
                state={{ item: entry }}
                onClick={() => saveAnimeMeta(target.provider, target.result.id, entry)}
                className="group block rounded-2xl outline-none"
              >
                <div className="relative aspect-[2/3] overflow-hidden rounded-2xl bg-ink-800 ring-1 ring-white/10 transition duration-300 ease-settle group-hover:-translate-y-1.5 group-hover:shadow-2xl group-hover:shadow-black group-hover:ring-white/45 group-focus-visible:ring-white">
                  <Poster
                    src={entry.image}
                    alt={entry.title}
                    title={entry.title}
                    className="grayscale-[0.35] transition duration-500 ease-settle group-hover:scale-[1.06] group-hover:grayscale-0"
                  />
                  <div className="absolute inset-0 bg-gradient-to-t from-ink-950/90 via-transparent to-ink-950/25 opacity-80 transition duration-300 group-hover:opacity-95" />
                  <div className="absolute inset-x-2 top-2 flex items-start justify-between gap-1">
                    {entry.format ? <Badge>{entry.format}</Badge> : <span />}
                    {entry.year ? <Badge>{entry.year}</Badge> : null}
                  </div>
                </div>
                <h3 className="mt-2.5 line-clamp-2 px-0.5 font-display text-[15px] font-semibold leading-snug text-mist-100 transition duration-200 ease-settle group-hover:text-white">
                  {entry.title}
                </h3>
              </Link>
            </li>
          ))}
        </ul>
      )}
    </section>
  )
}
