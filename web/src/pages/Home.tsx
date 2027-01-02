import { useCallback, useEffect, useMemo, useState } from 'react'
import { Link } from 'react-router-dom'
import { Flame, Pause, Play, Search, X } from 'lucide-react'
import { AnimeRow, CatalogRow, RowHeading } from '../components/AnimeRow'
import {
  Carousel,
  CarouselContent,
  CarouselItem,
  CarouselNext,
  CarouselPrevious,
} from '../components/carousel'
import { Poster } from '../components/AnimeCard'
import { SourcePicker } from '../components/SourcePicker'
import { buttonVariants, ErrorNote, Skeleton } from '../components/ui'
import { useCatalogSection, type CatalogState } from '../lib/useCatalog'
import {
  historyToEpisode,
  historyToItem,
  loadHistory,
  loadSource,
  removeHistory,
  saveAnimeMeta,
  userReady,
  type CatalogSource,
  type HistoryEntry,
} from '../lib/storage'
import type { UnifiedResult } from '../lib/types'
import {
  cx,
  errorSummary,
  formatStatus,
  isDataProvider,
  mergeErrors,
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

function Hero({ state }: { state: CatalogState }) {
  const { items, loading, error, errors } = state
  const featured = useMemo(() => items.filter((i) => i.image).slice(0, 5), [items])
  const [idx, setIdx] = useState(0)
  const [hovered, setHovered] = useState(false)
  const [focusWithin, setFocusWithin] = useState(false)
  const [userPaused, setUserPaused] = useState(false)
  const paused = hovered || focusWithin || userPaused
  const count = featured.length

  useEffect(() => {
    setIdx(0)
  }, [count])

  useEffect(() => {
    if (count < 2 || paused) return
    if (window.matchMedia('(prefers-reduced-motion: reduce)').matches) return
    // The timer restarts whenever the slide or pause state changes, matching
    // the dot progress bar which remounts on the same key.
    const id = window.setTimeout(() => setIdx((i) => (i + 1) % count), 9000)
    return () => window.clearTimeout(id)
  }, [count, idx, paused])

  const hero = featured[idx % Math.max(count, 1)]
  const heroLink = hero ? detailTarget(hero) : null

  return (
    <section
      className="grain relative overflow-hidden border-b border-white/5"
      onMouseEnter={() => setHovered(true)}
      onMouseLeave={() => setHovered(false)}
      onFocusCapture={() => setFocusWithin(true)}
      onBlurCapture={(e) => {
        const next = e.relatedTarget instanceof Node ? e.relatedTarget : null
        if (!e.currentTarget.contains(next)) setFocusWithin(false)
      }}
    >
      {hero?.image && (
        <>
          <img
            src={hero.image}
            alt=""
            aria-hidden
            className="absolute inset-0 h-full w-full animate-kenburns object-cover opacity-30 grayscale blur-3xl"
          />
          <div className="absolute inset-0 bg-gradient-to-r from-ink-950 via-ink-950/85 to-ink-950/30" />
          <div className="absolute inset-0 bg-gradient-to-t from-ink-950 via-transparent to-ink-950/40" />
          <div
            aria-hidden
            className="absolute inset-0 bg-[radial-gradient(60%_80%_at_75%_40%,rgba(255,255,255,0.06),transparent_70%)]"
          />
        </>
      )}

      <div className="relative mx-auto flex w-full max-w-[1440px] items-center px-4 py-10 md:min-h-[520px] md:px-8 md:py-16">
        {loading ? (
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
            <div key={hero.normalizedTitle} className="max-w-2xl">
              <p className="flex animate-fade-up items-center gap-2.5 text-[11px] font-semibold uppercase tracking-[0.24em] text-mist-300">
                <Flame className="h-3.5 w-3.5" />
                Trending now
              </p>
              <h1
                className="mt-3 line-clamp-3 animate-hero-in font-display text-4xl font-extrabold leading-[1.04] tracking-tight text-white sm:text-5xl lg:text-[3.5rem]"
                style={{ animationDelay: '60ms' }}
              >
                {hero.title}
              </h1>

              <div
                className="mt-4 flex animate-fade-up flex-wrap items-center gap-2 text-xs text-mist-300"
                style={{ animationDelay: '140ms' }}
              >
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
                <p
                  className="mt-3 animate-fade-up text-sm text-mist-400"
                  style={{ animationDelay: '190ms' }}
                >
                  {hero.genres.slice(0, 4).join(' / ')}
                </p>
              )}

              {hero.description && (
                <p
                  className="mt-4 line-clamp-3 max-w-xl animate-fade-up text-[15px] leading-relaxed text-mist-300"
                  style={{ animationDelay: '240ms' }}
                >
                  {plainText(hero.description)}
                </p>
              )}

              <div
                className="mt-7 flex animate-fade-up flex-wrap items-center gap-x-4 gap-y-3"
                style={{ animationDelay: '320ms' }}
              >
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
                  {orderedProviders(Object.keys(hero.providers))
                    .filter((p) => !isDataProvider(p))
                    .map((p) => (
                    <span key={p} className="inline-flex items-center gap-1.5 text-mist-200">
                      <span className={cx('h-1.5 w-1.5 rounded-full', providerMeta(p).dot)} />
                      {providerMeta(p).label}
                    </span>
                  ))}
                </span>
              </div>

              {count > 1 && (
                <div
                  className="mt-8 flex animate-fade-up items-center gap-1.5"
                  role="group"
                  aria-label="Featured titles"
                  style={{ animationDelay: '380ms' }}
                >
                  {featured.map((item, i) => (
                    <button
                      key={item.normalizedTitle}
                      type="button"
                      aria-label={`Show ${item.title}`}
                      aria-current={i === idx ? 'true' : undefined}
                      onClick={() => setIdx(i)}
                      className="group/dot flex h-6 min-w-6 items-center justify-center px-0.5"
                    >
                      <span
                        className={cx(
                          'relative block h-1.5 overflow-hidden rounded-full transition-all duration-300 ease-settle',
                          i === idx
                            ? 'w-10 bg-white/15'
                            : 'w-4 bg-white/20 group-hover/dot:bg-white/40',
                        )}
                      >
                        {i === idx && !paused && (
                          <span
                            key={idx}
                            className="absolute inset-y-0 left-0 animate-dot-progress rounded-full bg-white"
                          />
                        )}
                      </span>
                    </button>
                  ))}
                  <button
                    type="button"
                    onClick={() => setUserPaused((v) => !v)}
                    aria-label={userPaused ? 'Resume featured rotation' : 'Pause featured rotation'}
                    aria-pressed={userPaused}
                    className="ml-1 flex h-6 w-6 items-center justify-center rounded-full text-mist-300 ring-1 ring-white/10 transition duration-200 ease-settle hover:bg-white/10 hover:text-white"
                  >
                    {userPaused ? (
                      <Play className="h-3 w-3" />
                    ) : (
                      <Pause className="h-3 w-3" />
                    )}
                  </button>
                  <span className="ml-2 font-display text-xs font-semibold tabular-nums text-mist-500">
                    {String(idx + 1).padStart(2, '0')}
                    <span className="mx-1 text-mist-500">/</span>
                    {String(count).padStart(2, '0')}
                  </span>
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
              className="group relative hidden md:block"
              aria-label={`Open ${hero.title}`}
            >
              <div
                aria-hidden
                className="absolute -inset-8 rounded-[2.5rem] bg-gradient-to-br from-white/15 via-transparent to-transparent blur-3xl transition duration-500 group-hover:opacity-100"
              />
              <span
                aria-hidden
                className="pointer-events-none absolute -inset-3 rounded-[2rem] border border-white/10 transition duration-300 ease-settle group-hover:-translate-y-1.5 group-hover:border-white/25"
              />
              <div className="relative aspect-[2/3] w-52 animate-hero-in overflow-hidden rounded-3xl shadow-2xl shadow-black ring-1 ring-white/20 transition duration-300 ease-settle group-hover:-translate-y-1.5 group-hover:ring-white/40 lg:w-60" style={{ animationDelay: '120ms' }}>
                <Poster
                  src={hero.image}
                  alt={hero.title}
                  title={hero.title}
                  loading="eager"
                  className="transition-transform duration-500 ease-settle group-hover:scale-105"
                />
              </div>
            </Link>
          </div>
        ) : (
          <div className="max-w-2xl">
            <p className="flex items-center gap-2.5 text-[11px] font-semibold uppercase tracking-[0.24em] text-mist-300">
              <Flame className="h-3.5 w-3.5" />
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

      {!loading && error && (
        <p className="relative mx-auto max-w-[1440px] px-4 pb-6 text-xs text-mist-500 md:px-8">
          Trending could not be loaded: {error}
        </p>
      )}
      {!loading && !error && items.length === 0 && errors && (
        <p className="relative mx-auto max-w-[1440px] px-4 pb-6 text-xs text-mist-500 md:px-8">
          Sources unavailable: {errorSummary(errors)}
        </p>
      )}
    </section>
  )
}

function ContinueRow() {
  const [history, setHistory] = useState<HistoryEntry[]>(() => loadHistory())
  // History lives server-side now; re-read once hydration lands.
  useEffect(() => {
    userReady().then(() => setHistory(loadHistory()))
  }, [])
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
      <Carousel>
      <CarouselContent viewportClassName="-mx-4 px-4 pb-2 md:-mx-8 md:px-8">
        {history.map((entry) => {
          const pct =
            entry.duration > 0 ? Math.min(100, Math.round((entry.progress / entry.duration) * 100)) : 0
          return (
            <CarouselItem
              key={`${entry.provider}:${entry.animeId}`}
              className="relative w-[260px] sm:w-[300px]"
            >
              <Link
                to={`/watch/${encodeURIComponent(entry.provider)}/${encodeURIComponent(entry.animeId)}/${encodeURIComponent(entry.episodeId)}`}
                state={{ item: historyToItem(entry), episode: historyToEpisode(entry) }}
                className="group block overflow-hidden rounded-2xl bg-ink-800 ring-1 ring-white/10 transition duration-300 ease-settle hover:ring-white/40"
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
                  <span className="absolute left-3 top-3 flex h-9 w-9 items-center justify-center rounded-full bg-white/90 text-ink-950 opacity-0 transition duration-200 ease-settle group-hover:opacity-100">
                    <Play className="h-4 w-4 translate-x-0.5 fill-current" />
                  </span>
                  <div className="absolute inset-x-0 bottom-0 h-1 bg-white/15">
                    <div
                      className="h-full bg-white"
                      style={{ width: `${pct}%` }}
                    />
                  </div>
                </div>
              </Link>
              <button
                type="button"
                aria-label={`Remove ${entry.title} from continue watching`}
                onClick={() => remove(entry)}
                className="absolute right-2 top-2 flex h-9 w-9 items-center justify-center rounded-full bg-ink-950/80 text-mist-200 ring-1 ring-white/10 transition duration-200 ease-settle active:scale-[0.97] active:duration-100 hover:bg-white hover:text-ink-950"
              >
                <X className="h-3.5 w-3.5" />
              </button>
            </CarouselItem>
          )
        })}
      </CarouselContent>
      <CarouselPrevious className="absolute -left-2 top-1/2 z-10 -translate-y-1/2" />
      <CarouselNext className="absolute -right-2 top-1/2 z-10 -translate-y-1/2" />
      </Carousel>
    </section>
  )
}

interface RowError {
  error: string | null
  errors?: Record<string, string>
}

export function Home() {
  const [source, setSource] = useState<CatalogSource>(loadSource())
  const [rowErrors, setRowErrors] = useState<Record<string, RowError>>({})
  const providers = source || undefined
  const trending = useCatalogSection('trending', providers)

  const reportErrors = useCallback(
    (section: string, error: string | null, errors?: Record<string, string>) => {
      setRowErrors((prev) => {
        const existing = prev[section]
        if (existing && existing.error === error && existing.errors === errors) return prev
        if (!error && (!errors || Object.keys(errors).length === 0)) {
          if (!existing) return prev
          const next = { ...prev }
          delete next[section]
          return next
        }
        return { ...prev, [section]: { error, errors } }
      })
    },
    [],
  )

  const { firstError, mergedErrors } = useMemo(() => {
    let first: string | null = null
    const list: Array<Record<string, string> | undefined> = []
    for (const row of Object.values(rowErrors)) {
      if (row.error && !first) first = row.error
      list.push(row.errors)
    }
    return { firstError: first, mergedErrors: mergeErrors(list) }
  }, [rowErrors])
  const hasErrors = Boolean(firstError) || Object.keys(mergedErrors).length > 0

  return (
    <>
      <Hero state={trending} />
      <div className="mx-auto w-full max-w-[1440px] space-y-12 px-4 pb-16 pt-8 md:px-8">
        <ContinueRow />
        <div className="flex justify-end">
          <SourcePicker value={source} onChange={setSource} />
        </div>
        {hasErrors && (
          <ErrorNote
            message={
              firstError
                ? `Some catalog rows could not load: ${firstError}`
                : `Some sources are unavailable right now — ${errorSummary(mergedErrors)}`
            }
          />
        )}
        <CatalogRow title="Trending now" state={trending} id="trending" suppressErrors />
        <AnimeRow
          title="Most popular"
          section="popular"
          providers={providers}
          suppressErrors
          onErrors={reportErrors}
        />
        <AnimeRow
          title="Latest episodes"
          section="latest"
          providers={providers}
          suppressErrors
          onErrors={reportErrors}
        />
        <AnimeRow
          title="New releases"
          section="new"
          providers={providers}
          suppressErrors
          onErrors={reportErrors}
        />
        <AnimeRow
          title="Upcoming"
          section="upcoming"
          providers={providers}
          suppressErrors
          onErrors={reportErrors}
        />
        <AnimeRow
          title="Top rated"
          section="top"
          providers={providers}
          suppressErrors
          onErrors={reportErrors}
        />
      </div>
    </>
  )
}
