import { useEffect, useMemo, useState } from 'react'
import { Link } from 'react-router-dom'
import { Flame, Play, Search, X } from 'lucide-react'
import { AnimeRow, CatalogRow, RowHeading } from '../components/AnimeRow'
import { Poster } from '../components/AnimeCard'
import { buttonVariants, Skeleton } from '../components/ui'
import { useCatalogSection } from '../lib/useCatalog'
import {
  historyToEpisode,
  historyToItem,
  loadHistory,
  removeHistory,
  saveAnimeMeta,
  type HistoryEntry,
} from '../lib/storage'
import type { UnifiedResult } from '../lib/types'
import {
  cx,
  errorSummary,
  formatStatus,
  orderedProviders,
  plainText,
  primaryProvider,
  providerMeta,
} from '../lib/utils'

function detailTarget(item: UnifiedResult): string | null {
  const target = primaryProvider(item)
  if (!target) return null
  return `/anime/${encodeURIComponent(target.provider)}/${encodeURIComponent(target.result.id)}`
}

function Hero() {
  const trending = useCatalogSection('trending')
  const featured = useMemo(
    () => trending.items.filter((i) => i.image).slice(0, 5),
    [trending.items],
  )
  const [idx, setIdx] = useState(0)
  const [paused, setPaused] = useState(false)
  const count = featured.length

  useEffect(() => {
    setIdx(0)
  }, [count])

  useEffect(() => {
    if (paused || count < 2) return
    if (window.matchMedia('(prefers-reduced-motion: reduce)').matches) return
    const id = window.setInterval(() => setIdx((i) => (i + 1) % count), 9000)
    return () => window.clearInterval(id)
  }, [paused, count])

  const hero = featured[idx % Math.max(count, 1)]
  const heroLink = hero ? detailTarget(hero) : null

  return (
    <section
      className="grain relative overflow-hidden border-b border-white/5"
      onMouseEnter={() => setPaused(true)}
      onMouseLeave={() => setPaused(false)}
      onFocus={() => setPaused(true)}
      onBlur={() => setPaused(false)}
    >
      {hero?.image && (
        <>
          <img
            src={hero.image}
            alt=""
            aria-hidden
            className="absolute inset-0 h-full w-full scale-110 object-cover opacity-25 blur-3xl"
          />
          <div className="absolute inset-0 bg-gradient-to-r from-ink-950 via-ink-950/85 to-ink-950/30" />
          <div className="absolute inset-0 bg-gradient-to-t from-ink-950 via-transparent to-ink-950/40" />
        </>
      )}

      <div className="relative mx-auto flex w-full max-w-[1440px] items-center px-4 py-10 md:min-h-[520px] md:px-8 md:py-16">
        {trending.loading ? (
          <div className="grid w-full items-center gap-10 md:grid-cols-[minmax(0,1fr)_auto]">
            <div>
              <Skeleton className="h-4 w-32 rounded-full" />
              <Skeleton className="mt-5 h-12 w-4/5 rounded-2xl" />
              <Skeleton className="mt-3 h-12 w-3/5 rounded-2xl" />
              <Skeleton className="mt-6 h-4 w-2/3 rounded-full" />
              <Skeleton className="mt-6 h-12 w-40 rounded-full" />
            </div>
            <Skeleton className="hidden aspect-[2/3] w-52 rounded-3xl md:block lg:w-60" />
          </div>
        ) : hero && heroLink ? (
          <div className="grid w-full items-center gap-10 md:grid-cols-[minmax(0,1fr)_auto]">
            <div key={hero.normalizedTitle} className="max-w-2xl animate-fade-up">
              <p className="flex items-center gap-2 text-sm font-medium text-coral-300">
                <Flame className="h-4 w-4" />
                Trending now
              </p>
              <h1 className="mt-3 line-clamp-3 font-display text-4xl font-extrabold leading-[1.04] tracking-tight text-white sm:text-5xl lg:text-[3.5rem]">
                {hero.title}
              </h1>

              <div className="mt-4 flex flex-wrap items-center gap-2 text-xs text-mist-300">
                {[
                  hero.format,
                  hero.year ? String(hero.year) : '',
                  formatStatus(hero.status),
                  hero.episodes ? `${hero.episodes} episodes` : '',
                ]
                  .filter(Boolean)
                  .map((chip) => (
                    <span
                      key={chip}
                      className="rounded-full bg-white/[0.07] px-3 py-1 font-medium text-mist-200 ring-1 ring-white/10"
                    >
                      {chip}
                    </span>
                  ))}
              </div>

              {hero.genres && hero.genres.length > 0 && (
                <p className="mt-3 text-sm text-mist-400">{hero.genres.slice(0, 4).join(' / ')}</p>
              )}

              {hero.description && (
                <p className="mt-4 line-clamp-3 max-w-xl text-[15px] leading-relaxed text-mist-300">
                  {plainText(hero.description)}
                </p>
              )}

              <div className="mt-7 flex flex-wrap items-center gap-x-4 gap-y-3">
                <Link
                  to={heroLink}
                  state={{ item: hero }}
                  onClick={() => {
                    const t = primaryProvider(hero)
                    if (t) saveAnimeMeta(t.provider, t.result.id, hero)
                  }}
                  className={buttonVariants({ size: 'lg' })}
                >
                  <Play className="h-4 w-4 translate-x-0.5 fill-current" />
                  Watch now
                </Link>
                <span className="flex flex-wrap items-center gap-2 text-xs text-mist-400">
                  Available on
                  {orderedProviders(Object.keys(hero.providers)).map((p) => (
                    <span key={p} className="inline-flex items-center gap-1.5 text-mist-200">
                      <span className={cx('h-1.5 w-1.5 rounded-full', providerMeta(p).dot)} />
                      {providerMeta(p).label}
                    </span>
                  ))}
                </span>
              </div>

              {count > 1 && (
                <div className="mt-8 flex items-center gap-1.5" role="tablist" aria-label="Featured titles">
                  {featured.map((item, i) => (
                    <button
                      key={item.normalizedTitle}
                      type="button"
                      role="tab"
                      aria-selected={i === idx}
                      aria-label={`Show ${item.title}`}
                      onClick={() => setIdx(i)}
                      className={cx(
                        'h-1.5 rounded-full transition-all',
                        i === idx
                          ? 'w-9 bg-gradient-to-r from-iris-400 to-coral-400'
                          : 'w-4 bg-white/20 hover:bg-white/40',
                      )}
                    />
                  ))}
                </div>
              )}
            </div>

            <Link
              to={heroLink}
              state={{ item: hero }}
              onClick={() => {
                const t = primaryProvider(hero)
                if (t) saveAnimeMeta(t.provider, t.result.id, hero)
              }}
              className="group hidden md:block"
              aria-label={`Open ${hero.title}`}
            >
              <div className="aspect-[2/3] w-52 overflow-hidden rounded-3xl shadow-2xl shadow-ink-950/80 ring-1 ring-white/15 transition duration-300 group-hover:-translate-y-1 lg:w-60">
                <Poster
                  src={hero.image}
                  alt={hero.title}
                  title={hero.title}
                  className="transition duration-500 group-hover:scale-105"
                />
              </div>
            </Link>
          </div>
        ) : (
          <div className="max-w-2xl">
            <p className="flex items-center gap-2 text-sm font-medium text-coral-300">
              <Flame className="h-4 w-4" />
              Every source, one place
            </p>
            <h1 className="mt-3 font-display text-4xl font-extrabold leading-[1.02] tracking-tight text-white sm:text-5xl lg:text-6xl">
              Find something worth staying up for.
            </h1>
            <p className="mt-4 max-w-xl text-[15px] leading-relaxed text-mist-300">
              Search across every connected source, pick an episode, and let the gateway handle
              the rest.
            </p>
            <Link to="/search" className={buttonVariants({ size: 'lg', className: 'mt-7' })}>
              <Search className="h-4 w-4" />
              Browse anime
            </Link>
          </div>
        )}
      </div>

      {!trending.loading && trending.error && (
        <p className="relative mx-auto max-w-[1440px] px-4 pb-6 text-xs text-mist-500 md:px-8">
          Trending could not be loaded: {trending.error}
        </p>
      )}
      {!trending.loading && !trending.error && trending.items.length === 0 && trending.errors && (
        <p className="relative mx-auto max-w-[1440px] px-4 pb-6 text-xs text-mist-500 md:px-8">
          Sources unavailable: {errorSummary(trending.errors)}
        </p>
      )}
    </section>
  )
}

function ContinueRow() {
  const [history, setHistory] = useState<HistoryEntry[]>(() => loadHistory())
  if (history.length === 0) return null

  const remove = (entry: HistoryEntry) => {
    removeHistory(entry.provider, entry.animeId)
    setHistory((prev) =>
      prev.filter((h) => !(h.provider === entry.provider && h.animeId === entry.animeId)),
    )
  }

  return (
    <section>
      <RowHeading title="Continue watching" />
      <div className="no-scrollbar -mx-4 flex gap-4 overflow-x-auto px-4 pb-2 md:-mx-8 md:px-8">
        {history.map((entry) => {
          const pct =
            entry.duration > 0 ? Math.min(100, Math.round((entry.progress / entry.duration) * 100)) : 0
          return (
            <div
              key={`${entry.provider}:${entry.animeId}`}
              className="relative w-[260px] shrink-0 sm:w-[300px]"
            >
              <Link
                to={`/watch/${encodeURIComponent(entry.provider)}/${encodeURIComponent(entry.animeId)}/${encodeURIComponent(entry.episodeId)}`}
                state={{ item: historyToItem(entry), episode: historyToEpisode(entry) }}
                className="group block overflow-hidden rounded-2xl bg-ink-800 ring-1 ring-white/5 transition hover:ring-white/20"
              >
                <div className="relative aspect-video">
                  <Poster
                    src={entry.image}
                    alt={entry.title}
                    title={entry.title}
                    className="transition duration-500 group-hover:scale-[1.03]"
                  />
                  <div className="absolute inset-0 bg-gradient-to-t from-ink-950/95 via-ink-950/20 to-transparent" />
                  <div className="absolute inset-x-3 bottom-3">
                    <p className="line-clamp-1 font-display text-sm font-semibold text-white">
                      {entry.title}
                    </p>
                    <p className="mt-0.5 text-xs text-mist-300">Episode {entry.episodeNumber}</p>
                  </div>
                  <span className="absolute left-3 top-3 flex h-9 w-9 items-center justify-center rounded-full bg-white/90 text-ink-950 opacity-0 transition group-hover:opacity-100">
                    <Play className="h-4 w-4 translate-x-0.5 fill-current" />
                  </span>
                  <div className="absolute inset-x-0 bottom-0 h-1 bg-white/15">
                    <div
                      className="h-full bg-gradient-to-r from-iris-400 to-coral-400"
                      style={{ width: `${pct}%` }}
                    />
                  </div>
                </div>
              </Link>
              <button
                type="button"
                aria-label={`Remove ${entry.title} from continue watching`}
                onClick={() => remove(entry)}
                className="absolute right-2 top-2 flex h-7 w-7 items-center justify-center rounded-full bg-ink-950/80 text-mist-200 ring-1 ring-white/10 transition hover:bg-coral-500 hover:text-white"
              >
                <X className="h-3.5 w-3.5" />
              </button>
            </div>
          )
        })}
      </div>
    </section>
  )
}

export function Home() {
  const trending = useCatalogSection('trending')

  return (
    <>
      <Hero />
      <div className="mx-auto w-full max-w-[1440px] space-y-12 px-4 pb-16 pt-8 md:px-8">
        <ContinueRow />
        <CatalogRow title="Trending now" state={trending} id="trending" />
        <AnimeRow title="Most popular" section="popular" />
        <AnimeRow title="Latest episodes" section="latest" />
        <AnimeRow title="New releases" section="new" />
        <AnimeRow title="Upcoming" section="upcoming" />
        <AnimeRow title="Top rated" section="top" />
      </div>
    </>
  )
}
