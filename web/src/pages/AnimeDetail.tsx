import { useEffect, useMemo, useState } from 'react'
import { Link, useLocation, useNavigate, useParams } from 'react-router-dom'
import { ArrowLeft, Check, Play, Search } from 'lucide-react'
import { Poster } from '../components/AnimeCard'
import { Button, ErrorNote } from '../components/ui'
import { api } from '../lib/api'
import {
  historyToEpisode,
  loadAnimeMeta,
  loadHistory,
  loadProgressMap,
  saveAnimeMeta,
} from '../lib/storage'
import type { Episode, UnifiedResult } from '../lib/types'
import { cx, formatStatus, orderedProviders, plainText, providerMeta } from '../lib/utils'

export function AnimeDetail() {
  const { provider = '', id = '' } = useParams()
  const location = useLocation()
  const navigate = useNavigate()
  const stateItem = (location.state as { item?: UnifiedResult } | null)?.item
  const item = useMemo<UnifiedResult | null>(
    () => stateItem ?? loadAnimeMeta(provider, id),
    [stateItem, provider, id],
  )

  useEffect(() => {
    if (stateItem) saveAnimeMeta(provider, id, stateItem)
  }, [stateItem, provider, id])

  const result = item?.providers[provider]
  const slug = result?.slug
  const title = item?.title || result?.title || id
  const image = item?.image || result?.image
  const format = item?.format || result?.format
  const status = item?.status || result?.status
  const year = item?.year || result?.year
  const description = item?.description || result?.description || ''
  const genres = item?.genres || result?.genres || []

  const tabs = useMemo(
    () => orderedProviders([...(item ? Object.keys(item.providers) : []), provider]),
    [item, provider],
  )

  const [episodes, setEpisodes] = useState<Episode[]>([])
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState<string | null>(null)
  const [nonce, setNonce] = useState(0)

  useEffect(() => {
    const ctrl = new AbortController()
    setLoading(true)
    setError(null)
    setEpisodes([])
    api
      .episodes(provider, id, { slug }, ctrl.signal)
      .then((res) => {
        if (!ctrl.signal.aborted) setEpisodes(res.episodes)
      })
      .catch((e: Error) => {
        if (!ctrl.signal.aborted) setError(e.message)
      })
      .finally(() => {
        if (!ctrl.signal.aborted) setLoading(false)
      })
    return () => ctrl.abort()
  }, [provider, id, slug, nonce])

  const [filter, setFilter] = useState('')
  const [desc, setDesc] = useState(false)

  useEffect(() => {
    setFilter('')
    setDesc(false)
  }, [provider, id])

  const visible = useMemo(() => {
    const f = filter.trim().toLowerCase()
    const list = f
      ? episodes.filter(
          (ep) => ep.title.toLowerCase().includes(f) || String(ep.number).includes(f),
        )
      : episodes
    return [...list].sort((a, b) => (desc ? b.number - a.number : a.number - b.number))
  }, [episodes, filter, desc])

  const watched = useMemo(() => {
    const progress = loadProgressMap(provider)
    const map = new Map<string, number>()
    for (const ep of episodes) {
      const p = progress.get(ep.id)
      if (p && p.time > 5) {
        map.set(ep.id, p.duration > 0 ? Math.min(100, Math.round((p.time / p.duration) * 100)) : 1)
      }
    }
    return map
  }, [episodes, provider])

  const PAGE_SIZE = 48
  const [page, setPage] = useState(1)

  useEffect(() => {
    setPage(1)
  }, [filter, desc, provider, id, episodes])

  const pageCount = Math.max(1, Math.ceil(visible.length / PAGE_SIZE))
  const safePage = Math.min(page, pageCount)
  const paged = visible.slice((safePage - 1) * PAGE_SIZE, safePage * PAGE_SIZE)
  const changePage = (next: number) => {
    setPage(Math.min(Math.max(next, 1), pageCount))
    document.getElementById('episodes')?.scrollIntoView({ behavior: 'smooth', block: 'start' })
  }

  const history = useMemo(
    () => loadHistory().find((h) => h.provider === provider && h.animeId === id),
    [provider, id],
  )

  const totalEpisodes = item?.episodes || result?.episodes || episodes.length

  const currentItem = (): UnifiedResult =>
    item ?? {
      title,
      normalizedTitle: title.toLowerCase(),
      image,
      format,
      status,
      year,
      episodes: totalEpisodes,
      description,
      genres,
      providers: { [provider]: { id, title, image, format, status, year, description, genres } },
    }

  const playEpisode = (ep: Episode) => {
    const snapshot = currentItem()
    saveAnimeMeta(provider, id, snapshot)
    navigate(
      `/watch/${encodeURIComponent(provider)}/${encodeURIComponent(id)}/${encodeURIComponent(ep.id)}`,
      { state: { item: snapshot, episode: ep, episodes } },
    )
  }

  const switchProvider = (next: string) => {
    if (next === provider || !item) return
    const target = item.providers[next]
    if (!target) return
    saveAnimeMeta(next, target.id, item)
    navigate(`/anime/${encodeURIComponent(next)}/${encodeURIComponent(target.id)}`, {
      state: { item },
    })
  }

  const continueEpisode = history
    ? (episodes.find((e) => e.id === history.episodeId) ?? historyToEpisode(history))
    : null
  const startEpisode = useMemo(
    () => episodes.reduce<Episode | undefined>((min, ep) => (!min || ep.number < min.number ? ep : min), undefined),
    [episodes],
  )

  const chips = [
    format,
    year ? String(year) : '',
    formatStatus(status),
    totalEpisodes ? `${totalEpisodes} episodes` : '',
    `${tabs.length} ${tabs.length === 1 ? 'source' : 'sources'}`,
  ].filter(Boolean)

  return (
    <>
      <div className="relative overflow-hidden border-b border-white/5">
        {image && (
          <>
            <img
              src={image}
              alt=""
              aria-hidden
              className="absolute inset-0 h-full w-full scale-110 object-cover opacity-20 grayscale blur-3xl"
            />
            <div className="absolute inset-0 bg-gradient-to-b from-ink-950/50 via-ink-950/85 to-ink-950" />
          </>
        )}

        <div className="relative mx-auto w-full max-w-[1440px] px-4 pb-8 pt-6 md:px-8">
          <button
            type="button"
            onClick={() => navigate(-1)}
            className="inline-flex items-center gap-1.5 rounded-full px-3 py-1.5 text-sm text-mist-300 transition hover:bg-white/10 hover:text-white"
          >
            <ArrowLeft className="h-4 w-4" />
            Back
          </button>

          {!item && (
            <p className="mt-3 inline-flex items-center gap-2 rounded-full bg-white/[0.06] px-3 py-1 text-xs text-mist-200 ring-1 ring-white/15">
              Details for this title aren't saved — showing episodes from {provider}.
            </p>
          )}

          <div className="mt-5 grid gap-7 md:grid-cols-[200px_minmax(0,1fr)] md:gap-10">
            <div className="relative w-36 shrink-0 sm:w-44 md:w-full">
              <div
                aria-hidden
                className="absolute -inset-5 rounded-[2rem] bg-gradient-to-br from-white/15 via-transparent to-transparent blur-2xl"
              />
              <div className="relative aspect-[2/3] overflow-hidden rounded-2xl bg-ink-800 shadow-2xl shadow-ink-950/70 ring-1 ring-white/10">
                <Poster src={image} alt={title} title={title} />
              </div>
            </div>

            <div className="min-w-0 animate-fade-up">
              <h1 className="font-display text-3xl font-extrabold leading-tight tracking-tight text-white sm:text-4xl lg:text-5xl">
                {title}
              </h1>

              <div className="mt-4 flex flex-wrap items-center gap-2">
                {chips.map((chip) => (
                  <span
                    key={chip}
                    className="rounded-full bg-white/[0.07] px-3 py-1 text-xs font-medium text-mist-200 ring-1 ring-white/10"
                  >
                    {chip}
                  </span>
                ))}
              </div>

              {genres.length > 0 && (
                <div className="mt-3 flex flex-wrap gap-1.5">
                  {genres.map((g) => (
                    <span
                      key={g}
                      className="rounded-full px-2.5 py-1 text-xs text-mist-300 ring-1 ring-white/10"
                    >
                      {g}
                    </span>
                  ))}
                </div>
              )}

              {description && (
                <p className="mt-4 max-w-3xl text-[15px] leading-relaxed text-mist-300">
                  {plainText(description)}
                </p>
              )}

              <div className="mt-6 flex flex-wrap items-center gap-3">
                {continueEpisode ? (
                  <Button size="md" onClick={() => playEpisode(continueEpisode)}>
                    <Play className="h-4 w-4 translate-x-0.5 fill-current" />
                    Continue episode {continueEpisode.number}
                  </Button>
                ) : (
                  startEpisode && !loading && (
                    <Button size="md" onClick={() => playEpisode(startEpisode)}>
                      <Play className="h-4 w-4 translate-x-0.5 fill-current" />
                      Start episode {startEpisode.number}
                    </Button>
                  )
                )}

                <div className="flex flex-wrap items-center gap-1.5" role="tablist" aria-label="Sources">
                  {tabs.map((name) => {
                    const meta = providerMeta(name)
                    const active = name === provider
                    return (
                      <button
                        key={name}
                        type="button"
                        role="tab"
                        aria-selected={active}
                        disabled={!item?.providers[name] && !active}
                        onClick={() => switchProvider(name)}
                        className={cx(
                          'inline-flex items-center gap-1.5 rounded-full px-3.5 py-1.5 text-sm font-medium ring-1 transition duration-200 ease-settle active:scale-95 disabled:opacity-40',
                          active
                            ? 'bg-white text-ink-950 ring-white'
                            : 'text-mist-300 ring-white/10 hover:bg-white/[0.06] hover:text-white',
                        )}
                      >
                        <span className={cx('h-1.5 w-1.5 rounded-full', meta.dot)} />
                        {meta.label}
                      </button>
                    )
                  })}
                </div>
              </div>
            </div>
          </div>
        </div>
      </div>

      <div className="mx-auto w-full max-w-[1440px] px-4 py-8 md:px-8">
        <section
          id="episodes"
          className="animate-fade-up scroll-mt-24 rounded-3xl bg-white/[0.03] p-4 ring-1 ring-white/5 sm:p-6"
        >
          <div className="flex flex-wrap items-center justify-between gap-3">
            <div className="flex flex-wrap items-center gap-2.5">
              <h2 className="font-display text-xl font-bold uppercase tracking-[0.08em] text-white">Episodes</h2>
              <span className="rounded-full bg-white/[0.06] px-2.5 py-0.5 text-xs text-mist-300 ring-1 ring-white/10">
                {loading ? '…' : episodes.length}
              </span>
              <span
                className={cx(
                  'inline-flex items-center gap-1.5 rounded-full px-2.5 py-0.5 text-[11px] font-semibold ring-1',
                  providerMeta(provider).chip,
                )}
              >
                <span className={cx('h-1.5 w-1.5 rounded-full', providerMeta(provider).dot)} />
                {providerMeta(provider).label}
              </span>
            </div>

            <div className="flex items-center gap-2">
              <div className="relative">
                <Search className="pointer-events-none absolute left-3 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-mist-500" />
                <input
                  value={filter}
                  onChange={(e) => setFilter(e.target.value)}
                  placeholder="Find episode"
                  aria-label="Filter episodes"
                  className="h-9 w-40 rounded-full bg-white/[0.06] pl-8 pr-3 text-xs text-mist-100 outline-none ring-1 ring-white/10 transition placeholder:text-mist-500 focus:ring-iris-400/60 sm:w-48"
                />
              </div>
              <button
                type="button"
                onClick={() => setDesc((d) => !d)}
                className="h-9 rounded-full bg-white/[0.06] px-3.5 text-xs font-medium text-mist-300 ring-1 ring-white/10 transition hover:bg-white/10 hover:text-white"
              >
                {desc ? 'Newest first' : 'Oldest first'}
              </button>
            </div>
          </div>

          <div className="mt-5">
            {error ? (
              <ErrorNote message={error} onRetry={() => setNonce((n) => n + 1)} />
            ) : loading ? (
              <div className="grid grid-cols-1 gap-2 sm:grid-cols-2 lg:grid-cols-3">
                {Array.from({ length: 12 }).map((_, i) => (
                  <div key={i} className="skeleton h-[58px] rounded-xl" />
                ))}
              </div>
            ) : visible.length === 0 ? (
              <p className="rounded-2xl bg-white/[0.02] px-4 py-6 text-sm text-mist-400">
                {filter
                  ? 'No episodes match that filter.'
                  : 'No episodes available on this source. Try another source tab.'}
              </p>
            ) : (
              <>
                <div className="grid grid-cols-1 gap-2 sm:grid-cols-2 lg:grid-cols-3">
                  {paged.map((ep, i) => {
                  const pct = watched.get(ep.id)
                  const isContinue = history?.episodeId === ep.id
                  return (
                    <button
                      key={ep.id}
                      type="button"
                      onClick={() => playEpisode(ep)}
                      style={{ animationDelay: `${Math.min(i, 12) * 28}ms` }}
                      className={cx(
                        'group flex animate-fade-up items-center gap-3 rounded-xl px-3 py-2.5 text-left ring-1 transition duration-200 ease-settle active:scale-[0.99]',
                        isContinue
                          ? 'bg-iris-500/15 ring-iris-400/40 hover:bg-iris-500/25'
                          : 'bg-white/[0.04] ring-white/5 hover:bg-white/10 hover:ring-white/15',
                      )}
                    >
                      <span className="flex h-9 w-9 shrink-0 items-center justify-center rounded-lg bg-ink-800 font-display text-xs font-bold text-mist-200 ring-1 ring-white/5">
                        {ep.number || '–'}
                      </span>
                      <span className="min-w-0 flex-1">
                        <span className="block truncate text-sm font-medium text-mist-100">
                          {ep.title || `Episode ${ep.number}`}
                        </span>
                        {pct !== undefined && (
                          <span className="mt-0.5 block text-[11px] text-mist-500">
                            {pct >= 100 ? 'Watched' : `${pct}% watched`}
                          </span>
                        )}
                      </span>
                      {pct !== undefined ? (
                        <Check className="h-4 w-4 shrink-0 text-mint-400" />
                      ) : (
                        <Play className="h-3.5 w-3.5 shrink-0 text-mist-500 transition group-hover:text-white" />
                      )}
                    </button>
                  )
                  })}
                </div>
                {pageCount > 1 && (
                  <div className="mt-4 flex flex-wrap items-center justify-between gap-3">
                    <p className="text-xs text-mist-500">
                      Showing {(safePage - 1) * PAGE_SIZE + 1}–
                      {Math.min(safePage * PAGE_SIZE, visible.length)} of {visible.length} episodes
                    </p>
                    <div className="flex items-center gap-1.5">
                      <button
                        type="button"
                        disabled={safePage <= 1}
                        onClick={() => changePage(safePage - 1)}
                        className="h-8 rounded-full bg-white/[0.06] px-3.5 text-xs font-medium text-mist-200 ring-1 ring-white/10 transition hover:bg-white/10 hover:text-white disabled:opacity-35"
                      >
                        Previous
                      </button>
                      <span className="px-2 text-xs tabular-nums text-mist-400">
                        Page {safePage} / {pageCount}
                      </span>
                      <button
                        type="button"
                        disabled={safePage >= pageCount}
                        onClick={() => changePage(safePage + 1)}
                        className="h-8 rounded-full bg-white/[0.06] px-3.5 text-xs font-medium text-mist-200 ring-1 ring-white/10 transition hover:bg-white/10 hover:text-white disabled:opacity-35"
                      >
                        Next
                      </button>
                    </div>
                  </div>
                )}
              </>
            )}
          </div>
        </section>

        <p className="mt-6 text-xs text-mist-500">
          Not the right title?{' '}
          <Link to="/search" className="text-iris-300 underline-offset-4 hover:underline">
            Search for another
          </Link>
          .
        </p>
      </div>
    </>
  )
}
