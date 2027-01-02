import { useEffect, useMemo, useState } from 'react'
import { Link, useLocation, useNavigate, useParams } from 'react-router-dom'
import {
  ArrowLeft,
  ArrowUpDown,
  CalendarDays,
  Check,
  ChevronDown,
  ChevronLeft,
  ChevronRight,
  Clapperboard,
  Globe2,
  LayoutGrid,
  Layers,
  List,
  Play,
  Radio,
  Search,
  SearchX,
  X,
} from 'lucide-react'
import { Poster } from '../components/AnimeCard'
import { Badge, Button, ErrorNote } from '../components/ui'
import { api } from '../lib/api'
import {
  historyToEpisode,
  loadAnimeMeta,
  loadHistory,
  loadProgressMap,
  saveAnimeMeta,
  userReady,
} from '../lib/storage'
import type { Episode, UnifiedResult } from '../lib/types'
import {
  STREAMING_PROVIDERS,
  cx,
  formatStatus,
  isDataProvider,
  orderedProviders,
  plainText,
  providerMeta,
} from '../lib/utils'

type EpisodeView = 'grid' | 'list'
type StatusFilter = 'all' | 'unwatched' | 'watched'

// EpisodeTile renders one poster card in the grid layout. The thumbnail is
// the visual anchor; its load state is local so a broken image on one
// episode never affects its siblings.
function EpisodeTile({
  ep,
  pct,
  isContinue,
  delay,
  onPlay,
}: {
  ep: Episode
  pct?: number
  isContinue: boolean
  delay: number
  onPlay: () => void
}) {
  const [thumbFailed, setThumbFailed] = useState(false)
  const showThumb = Boolean(ep.image) && !thumbFailed

  return (
    <button
      type="button"
      onClick={onPlay}
      style={{ animationDelay: `${delay}ms` }}
      className={cx(
        'group relative flex animate-fade-up flex-col overflow-hidden rounded-2xl text-left ring-1 transition duration-200 ease-settle hover:-translate-y-0.5 active:scale-[0.99]',
        isContinue
          ? 'bg-iris-500/10 ring-iris-400/40 hover:ring-iris-400/60'
          : 'bg-white/[0.03] ring-white/5 hover:bg-white/[0.06] hover:ring-white/15',
      )}
    >
      <span className="relative block aspect-video w-full overflow-hidden bg-ink-900">
        {showThumb ? (
          <img
            src={ep.image}
            alt=""
            aria-hidden
            loading="lazy"
            onError={() => setThumbFailed(true)}
            className="absolute inset-0 h-full w-full object-cover transition duration-300 ease-settle group-hover:scale-[1.04]"
          />
        ) : (
          <span className="flex h-full w-full items-center justify-center bg-gradient-to-br from-white/[0.06] to-transparent font-display text-2xl font-extrabold text-mist-500">
            {ep.number || '–'}
          </span>
        )}
        <span className="absolute left-2 top-2 rounded-full bg-ink-950/80 px-2 py-0.5 font-display text-[11px] font-bold text-white ring-1 ring-white/15 backdrop-blur">
          Ep {ep.number || '–'}
        </span>
        {isContinue && (
          <span className="absolute right-2 top-2 rounded-full bg-iris-500 px-2 py-0.5 text-[10px] font-bold uppercase tracking-wide text-white shadow-lg shadow-iris-500/40">
            Up next
          </span>
        )}
        {pct !== undefined && pct < 100 && (
          <span className="absolute bottom-2 right-2 rounded-full bg-ink-950/80 px-1.5 py-0.5 text-[10px] font-semibold text-mist-200 backdrop-blur">
            {pct}%
          </span>
        )}
        <span
          aria-hidden
          className="absolute inset-0 flex items-center justify-center bg-ink-950/0 transition duration-200 ease-settle group-hover:bg-ink-950/35"
        >
          <Play className="h-8 w-8 translate-y-0.5 fill-white text-white opacity-0 drop-shadow-lg transition duration-200 ease-settle group-hover:opacity-100" />
        </span>
        {pct !== undefined && (
          <span className="absolute inset-x-0 bottom-0 h-1 bg-white/10">
            <span
              className="block h-full bg-mist-100 transition-[width] duration-300 ease-settle"
              style={{ width: `${pct}%` }}
            />
          </span>
        )}
      </span>
      <span className="flex min-w-0 items-center gap-2 px-3 py-2.5">
        <span className="min-w-0 flex-1 truncate text-sm font-medium text-mist-100">
          {ep.title || `Episode ${ep.number}`}
        </span>
        {pct !== undefined ? (
          <Check className="h-4 w-4 shrink-0 text-mint-400" />
        ) : (
          <Play className="h-3 w-3 shrink-0 fill-current text-mist-500 transition duration-200 ease-settle group-hover:text-white" />
        )}
      </span>
    </button>
  )
}

// EpisodeRow renders one row in the dense list layout, with the same
// self-contained thumbnail fallback behavior as EpisodeTile.
function EpisodeRow({
  ep,
  pct,
  isContinue,
  delay,
  bordered,
  onPlay,
}: {
  ep: Episode
  pct?: number
  isContinue: boolean
  delay: number
  bordered: boolean
  onPlay: () => void
}) {
  const [thumbFailed, setThumbFailed] = useState(false)
  const showThumb = Boolean(ep.image) && !thumbFailed

  return (
    <button
      type="button"
      onClick={onPlay}
      style={{ animationDelay: `${delay}ms` }}
      className={cx(
        'group relative flex animate-fade-up items-center gap-3 overflow-hidden px-3.5 py-2.5 text-left transition duration-200 ease-settle',
        bordered && 'border-t border-white/5',
        isContinue ? 'bg-iris-500/10 hover:bg-iris-500/20' : 'bg-white/[0.02] hover:bg-white/[0.07]',
      )}
    >
      {pct !== undefined && (
        <span
          aria-hidden
          className="absolute inset-y-0 left-0 bg-white/[0.05] transition-[width] duration-300 ease-settle"
          style={{ width: `${pct}%` }}
        />
      )}
      <span className="relative h-11 w-[72px] shrink-0 overflow-hidden rounded-lg bg-ink-900 ring-1 ring-white/10 transition duration-200 ease-settle group-hover:ring-white/25">
        {showThumb ? (
          <img
            src={ep.image}
            alt=""
            aria-hidden
            loading="lazy"
            onError={() => setThumbFailed(true)}
            className="h-full w-full object-cover"
          />
        ) : (
          <span className="flex h-full w-full items-center justify-center font-display text-sm font-extrabold text-mist-600">
            {ep.number || '–'}
          </span>
        )}
        {pct !== undefined && pct >= 100 && (
          <span className="absolute inset-0 bg-mint-500/15 ring-1 ring-inset ring-mint-400/30" />
        )}
      </span>
      <span className="relative w-8 shrink-0 text-center font-display text-xs font-bold text-mist-400">
        {ep.number || '–'}
      </span>
      <span className="relative min-w-0 flex-1 truncate text-sm font-medium text-mist-100">
        {ep.title || `Episode ${ep.number}`}
      </span>
      {isContinue && <Badge className="relative shrink-0">Up next</Badge>}
      {pct !== undefined && pct < 100 && (
        <span className="relative shrink-0 text-[11px] text-mist-500">{pct}%</span>
      )}
      {pct !== undefined ? (
        <Check className="relative h-4 w-4 shrink-0 text-mint-400" />
      ) : (
        <Play className="relative h-3.5 w-3.5 shrink-0 text-mist-500 transition duration-200 ease-settle group-hover:text-white" />
      )}
    </button>
  )
}

export function AnimeDetail() {
  const { provider = '', id = '' } = useParams()
  const location = useLocation()
  const navigate = useNavigate()
  const stateItem = (location.state as { item?: UnifiedResult } | null)?.item
  const routeKey = `${provider}:${id}`
  const dataOnly = isDataProvider(provider)
  // Direct URL visits (pasted links) carry no router state or saved meta. For
  // data providers the id is numeric and their search resolves it by ID.
  const [hydrated, setHydrated] = useState<{ key: string; item: UnifiedResult } | null>(null)
  const hydratedItem = hydrated?.key === routeKey ? hydrated.item : null
  const item = useMemo<UnifiedResult | null>(
    () => stateItem ?? loadAnimeMeta(provider, id) ?? hydratedItem,
    [stateItem, provider, id, hydratedItem],
  )

  useEffect(() => {
    if (item || !dataOnly) return
    const ctrl = new AbortController()
    api
      .search({ q: id, providers: provider }, ctrl.signal)
      .then((res) => {
        if (ctrl.signal.aborted) return
        const hit = res.results.find((r) => r.providers[provider])
        if (hit) {
          setHydrated({
            key: routeKey,
            item: { ...hit, providers: { [provider]: hit.providers[provider] } },
          })
        }
      })
      .catch(() => {
        // No metadata — the page still renders with the raw id as title.
      })
    return () => ctrl.abort()
  }, [item, dataOnly, provider, id, routeKey])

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

  // anilist/jikan are metadata-only: never offer them as watch sources.
  // Streaming sources are looked up across the streaming providers and merged
  // into the watch tabs so every provider that carries the title is selectable
  // — including on a data-provider page opened from a single-source card.
  const itemTitle = item?.title ?? ''
  const [matchResult, setMatchResult] = useState<{
    title: string
    match: UnifiedResult | null
  } | null>(null)
  useEffect(() => {
    if (!itemTitle) return
    const ctrl = new AbortController()
    api
      .match(itemTitle, { providers: STREAMING_PROVIDERS }, ctrl.signal)
      .then((res) => {
        if (!ctrl.signal.aborted) setMatchResult({ title: itemTitle, match: res.match })
      })
      .catch(() => {
        if (!ctrl.signal.aborted) setMatchResult({ title: itemTitle, match: null })
      })
    return () => ctrl.abort()
  }, [itemTitle])
  const matchForTitle = matchResult?.title === itemTitle ? matchResult : null
  const matchPending = Boolean(itemTitle) && !matchForTitle
  const sourceMatch = matchForTitle?.match ?? null
  const providerMap = useMemo(
    () => ({ ...(sourceMatch?.providers ?? {}), ...(item?.providers ?? {}) }),
    [item, sourceMatch],
  )
  const tabs = useMemo(
    () =>
      orderedProviders([...Object.keys(providerMap), provider]).filter(
        (name) => !isDataProvider(name),
      ),
    [providerMap, provider],
  )
  const sourcesLoading = dataOnly && Boolean(item) && matchPending

  // Data provider: no playback here — jump to the first streaming source once
  // the lookup finds one.
  useEffect(() => {
    if (!item || !dataOnly) return
    const first = orderedProviders(Object.keys(providerMap)).find(
      (n) => !isDataProvider(n) && providerMap[n],
    )
    if (!first) return
    const target = providerMap[first]
    const merged: UnifiedResult = { ...item, providers: providerMap }
    saveAnimeMeta(first, target.id, merged)
    navigate(`/anime/${encodeURIComponent(first)}/${encodeURIComponent(target.id)}`, {
      state: { item: merged },
      replace: true,
    })
  }, [item, dataOnly, providerMap, navigate])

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
      .episodes(provider, id, { slug, title }, ctrl.signal)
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
  }, [provider, id, slug, title, nonce])

  // History/progress live server-side; re-read once hydration lands.
  const [userTick, setUserTick] = useState(0)
  useEffect(() => {
    userReady().then(() => setUserTick((t) => t + 1))
  }, [])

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
  }, [episodes, provider, userTick])

  const [filter, setFilter] = useState('')
  const [desc, setDesc] = useState(false)
  const [descExpanded, setDescExpanded] = useState(false)
  const [pastHero, setPastHero] = useState(false)
  const [view, setView] = useState<EpisodeView>('grid')
  const [statusFilter, setStatusFilter] = useState<StatusFilter>('all')
  const [jumpValue, setJumpValue] = useState('')

  useEffect(() => {
    setFilter('')
    setDesc(false)
    setDescExpanded(false)
    setStatusFilter('all')
    setJumpValue('')
  }, [provider, id])

  useEffect(() => {
    const onScroll = () => setPastHero(window.scrollY > 320)
    onScroll()
    window.addEventListener('scroll', onScroll, { passive: true })
    return () => window.removeEventListener('scroll', onScroll)
  }, [])

  const plainDescription = useMemo(() => plainText(description), [description])
  const isLongDescription = plainDescription.length > 260

  const visible = useMemo(() => {
    const f = filter.trim().toLowerCase()
    let list = f
      ? episodes.filter(
          (ep) => ep.title.toLowerCase().includes(f) || String(ep.number).includes(f),
        )
      : episodes
    if (statusFilter !== 'all') {
      list = list.filter((ep) => (statusFilter === 'watched' ? watched.has(ep.id) : !watched.has(ep.id)))
    }
    return [...list].sort((a, b) => (desc ? b.number - a.number : a.number - b.number))
  }, [episodes, filter, desc, statusFilter, watched])

  const PAGE_SIZE = 48
  const [page, setPage] = useState(1)

  useEffect(() => {
    setPage(1)
  }, [filter, desc, statusFilter, provider, id, episodes])

  const pageCount = Math.max(1, Math.ceil(visible.length / PAGE_SIZE))
  const safePage = Math.min(page, pageCount)
  const paged = visible.slice((safePage - 1) * PAGE_SIZE, safePage * PAGE_SIZE)
  const changePage = (next: number) => {
    setPage(Math.min(Math.max(next, 1), pageCount))
    document.getElementById('episodes')?.scrollIntoView({ behavior: 'smooth', block: 'start' })
  }

  const jumpToEpisode = (e: React.FormEvent) => {
    e.preventDefault()
    const num = parseInt(jumpValue, 10)
    if (!Number.isFinite(num)) return
    const idx = visible.findIndex((ep) => ep.number === num)
    if (idx === -1) return
    setPage(Math.floor(idx / PAGE_SIZE) + 1)
    setJumpValue('')
    document.getElementById('episodes')?.scrollIntoView({ behavior: 'smooth', block: 'start' })
  }

  const history = useMemo(
    () => loadHistory().find((h) => h.provider === provider && h.animeId === id),
    [provider, id, userTick],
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

  const firstStreaming = () =>
    orderedProviders(Object.keys(providerMap)).find(
      (n) => !isDataProvider(n) && providerMap[n],
    )

  const playEpisode = (ep: Episode) => {
    if (dataOnly) {
      // Metadata providers can't play — open the first streaming source's
      // detail page instead of bouncing through Watch.
      const first = firstStreaming()
      if (!first) return
      const target = providerMap[first]
      const merged: UnifiedResult = { ...currentItem(), providers: providerMap }
      saveAnimeMeta(first, target.id, merged)
      navigate(`/anime/${encodeURIComponent(first)}/${encodeURIComponent(target.id)}`, {
        state: { item: merged },
        replace: true,
      })
      return
    }
    const snapshot = currentItem()
    saveAnimeMeta(provider, id, snapshot)
    navigate(
      `/watch/${encodeURIComponent(provider)}/${encodeURIComponent(id)}/${encodeURIComponent(ep.id)}`,
      { state: { item: snapshot, episode: ep, episodes } },
    )
  }

  const switchProvider = (next: string) => {
    if (next === provider || !item) return
    const target = providerMap[next]
    if (!target) return
    // Carry the merged providers along so the target page keeps every source tab.
    const merged: UnifiedResult = { ...item, providers: providerMap }
    saveAnimeMeta(next, target.id, merged)
    navigate(`/anime/${encodeURIComponent(next)}/${encodeURIComponent(target.id)}`, {
      state: { item: merged },
    })
  }

  const continueEpisode = history
    ? (episodes.find((e) => e.id === history.episodeId) ?? historyToEpisode(history))
    : null
  const startEpisode = useMemo(
    () => episodes.reduce<Episode | undefined>((min, ep) => (!min || ep.number < min.number ? ep : min), undefined),
    [episodes],
  )

  type Chip = { icon: typeof Clapperboard; label: string; pulse?: boolean }

  const chipItems: Chip[] = [
    format ? { icon: Clapperboard, label: format } : null,
    year ? { icon: CalendarDays, label: String(year) } : null,
    status
      ? { icon: Radio, label: formatStatus(status), pulse: /releas|ongoing/i.test(status) }
      : null,
    totalEpisodes ? { icon: Layers, label: `${totalEpisodes} episodes` } : null,
    {
      icon: Globe2,
      label: sourcesLoading
        ? 'Finding sources…'
        : `${tabs.length} ${tabs.length === 1 ? 'source' : 'sources'}`,
    },
  ].filter((c): c is Chip => c !== null)

  const nextUp = continueEpisode ?? (!loading ? startEpisode : undefined)

  const statusFilters: { key: StatusFilter; label: string; count: number }[] = [
    { key: 'all', label: 'All', count: episodes.length },
    { key: 'unwatched', label: 'Unwatched', count: episodes.length - watched.size },
    { key: 'watched', label: 'Watched', count: watched.size },
  ]

  return (
    <>
      {pastHero && (
        <div className="fixed inset-x-0 top-16 z-40 hidden border-b border-white/10 bg-ink-950/90 backdrop-blur-xl animate-fade-in sm:block">
          <div className="mx-auto flex h-14 w-full max-w-[1440px] items-center gap-3 px-4 md:px-8">
            <div className="h-9 w-9 shrink-0 overflow-hidden rounded-lg ring-1 ring-white/10">
              <Poster src={image} alt="" title={title} />
            </div>
            <p className="min-w-0 flex-1 truncate font-display text-sm font-semibold text-white">{title}</p>
            {nextUp && !dataOnly && (
              <Button size="sm" onClick={() => playEpisode(nextUp)}>
                <Play className="h-3.5 w-3.5 translate-x-0.5 fill-current" />
                Ep {nextUp.number}
              </Button>
            )}
          </div>
        </div>
      )}

      <div className="relative overflow-hidden border-b border-white/5">
        {image && (
          <>
            <img
              src={image}
              alt=""
              aria-hidden
              className="animate-kenburns absolute inset-0 h-full w-full object-cover opacity-20 grayscale blur-3xl"
            />
            <div
              aria-hidden
              className="absolute inset-0 bg-[radial-gradient(ellipse_80%_50%_at_50%_-10%,rgba(255,255,255,0.08),transparent)]"
            />
            <div className="absolute inset-0 bg-gradient-to-b from-ink-950/50 via-ink-950/85 to-ink-950" />
          </>
        )}

        <div className="relative mx-auto w-full max-w-[1440px] px-4 pb-8 pt-6 md:px-8">
          <button
            type="button"
            onClick={() => navigate(-1)}
            className="inline-flex items-center gap-1.5 rounded-full bg-white/[0.06] px-3 py-1.5 text-sm text-mist-300 ring-1 ring-white/10 backdrop-blur transition duration-200 ease-settle hover:bg-white/10 hover:text-white"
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
            <div className="group relative w-36 shrink-0 sm:w-44 md:w-full">
              <div
                aria-hidden
                className="absolute -inset-5 rounded-[2rem] bg-gradient-to-br from-white/15 via-transparent to-transparent blur-2xl transition-opacity duration-500 ease-settle group-hover:opacity-80"
              />
              <div className="relative aspect-[2/3] overflow-hidden rounded-2xl bg-ink-800 shadow-2xl shadow-ink-950/70 ring-1 ring-white/10 transition duration-500 ease-settle group-hover:-translate-y-1 group-hover:shadow-[0_30px_60px_-15px_rgba(0,0,0,0.85)] group-hover:ring-white/25">
                <Poster src={image} alt={title} title={title} />
              </div>
            </div>

            <div className="min-w-0 animate-fade-up">
              <h1 className="font-display text-3xl font-extrabold leading-tight tracking-tight text-white drop-shadow-[0_4px_30px_rgba(0,0,0,0.55)] sm:text-4xl lg:text-5xl">
                {title}
              </h1>

              <div className="mt-4 flex flex-wrap items-center gap-2">
                {chipItems.map(({ icon: Icon, label, pulse }) => (
                  <span
                    key={label}
                    className="inline-flex items-center gap-1.5 rounded-full bg-white/[0.07] px-3 py-1 text-xs font-medium text-mist-200 ring-1 ring-white/10 transition duration-200 ease-settle hover:bg-white/10"
                  >
                    {pulse ? (
                      <span className="relative flex h-2 w-2 shrink-0">
                        <span className="absolute inline-flex h-full w-full animate-ping rounded-full bg-mist-200 opacity-60" />
                        <span className="relative inline-flex h-2 w-2 rounded-full bg-mist-200" />
                      </span>
                    ) : (
                      <Icon className="h-3.5 w-3.5 shrink-0 text-mist-400" />
                    )}
                    {label}
                  </span>
                ))}
              </div>

              {genres.length > 0 && (
                <div className="mt-3 flex flex-wrap gap-1.5">
                  {genres.map((g) => (
                    <span
                      key={g}
                      className="rounded-full px-2.5 py-1 text-xs text-mist-300 ring-1 ring-white/10 transition duration-200 ease-settle hover:bg-white/[0.06] hover:text-mist-100 hover:ring-white/20"
                    >
                      {g}
                    </span>
                  ))}
                </div>
              )}

              {description && (
                <div className="mt-4 max-w-3xl">
                  <p
                    className={cx(
                      'text-[15px] leading-relaxed text-mist-300',
                      !descExpanded && isLongDescription && 'line-clamp-3',
                    )}
                  >
                    {plainDescription}
                  </p>
                  {isLongDescription && (
                    <button
                      type="button"
                      onClick={() => setDescExpanded((v) => !v)}
                      className="mt-1.5 inline-flex items-center gap-1 text-xs font-semibold text-mist-100 transition duration-200 ease-settle hover:text-white"
                    >
                      {descExpanded ? 'Show less' : 'Show more'}
                      <ChevronDown
                        className={cx(
                          'h-3.5 w-3.5 transition-transform duration-200 ease-settle',
                          descExpanded && 'rotate-180',
                        )}
                      />
                    </button>
                  )}
                </div>
              )}

              <div className="mt-6 flex flex-wrap items-center gap-3">
                {!dataOnly &&
                  (continueEpisode ? (
                    <Button
                      size="md"
                      className="shadow-xl shadow-white/10"
                      onClick={() => playEpisode(continueEpisode)}
                    >
                      <Play className="h-4 w-4 translate-x-0.5 fill-current" />
                      Continue episode {continueEpisode.number}
                    </Button>
                  ) : (
                    startEpisode &&
                    !loading && (
                      <Button
                        size="md"
                        className="shadow-xl shadow-white/10"
                        onClick={() => playEpisode(startEpisode)}
                      >
                        <Play className="h-4 w-4 translate-x-0.5 fill-current" />
                        Start episode {startEpisode.number}
                      </Button>
                    )
                  ))}

                <div className="flex flex-wrap items-center gap-2">
                  <span className="text-xs font-semibold uppercase tracking-wide text-mist-500">
                    Watch on
                  </span>
                  {tabs.length > 0 ? (
                    <div
                      className="flex flex-wrap items-center gap-1 rounded-full bg-white/[0.03] p-1 ring-1 ring-white/5"
                      role="tablist"
                      aria-label="Sources"
                    >
                      {tabs.map((name) => {
                        const meta = providerMeta(name)
                        const active = name === provider
                        return (
                          <button
                            key={name}
                            type="button"
                            role="tab"
                            aria-selected={active}
                            disabled={!providerMap[name] && !active}
                            onClick={() => switchProvider(name)}
                            className={cx(
                              'inline-flex items-center gap-1.5 rounded-full px-3.5 py-1.5 text-sm font-medium ring-1 transition duration-200 ease-settle active:scale-95 disabled:opacity-40',
                              active
                                ? 'bg-white text-ink-950 ring-white shadow-sm shadow-white/20'
                                : 'text-mist-300 ring-transparent hover:bg-white/[0.06] hover:text-white',
                            )}
                          >
                            <span className={cx('h-1.5 w-1.5 rounded-full', meta.dot)} />
                            {meta.label}
                          </button>
                        )
                      })}
                    </div>
                  ) : (
                    <span className="text-sm text-mist-400">
                      {sourcesLoading
                        ? 'Looking up streaming sources…'
                        : 'No streaming source available for this title.'}
                    </span>
                  )}
                </div>
              </div>
            </div>
          </div>
        </div>
      </div>

      <div className="mx-auto w-full max-w-[1440px] px-4 py-8 md:px-8">
        <section
          id="episodes"
          className="animate-fade-up relative scroll-mt-32 overflow-hidden rounded-3xl bg-white/[0.03] p-4 shadow-2xl shadow-black/20 ring-1 ring-white/5 sm:p-6"
        >
          <div
            aria-hidden
            className="pointer-events-none absolute -top-28 right-[-4rem] h-72 w-72 rounded-full bg-white/[0.04] blur-[90px]"
          />
          <div
            aria-hidden
            className="pointer-events-none absolute inset-x-6 top-0 h-px bg-gradient-to-r from-transparent via-white/15 to-transparent"
          />

          <div className="relative">
            <div className="flex flex-wrap items-center justify-between gap-3">
              <div className="flex flex-wrap items-center gap-2.5">
                <h2 className="flex items-center gap-2 font-display text-xl font-bold uppercase tracking-[0.08em] text-white">
                  <Layers className="h-4 w-4 text-mist-400" />
                  Episodes
                </h2>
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
                    className={cx(
                      'h-9 w-40 rounded-full bg-white/[0.06] pl-8 text-xs text-mist-100 outline-none ring-1 ring-white/10 transition duration-200 ease-settle placeholder:text-mist-500 focus:ring-iris-400/60 sm:w-48',
                      filter ? 'pr-7' : 'pr-3',
                    )}
                  />
                  {filter && (
                    <button
                      type="button"
                      onClick={() => setFilter('')}
                      aria-label="Clear filter"
                      className="absolute right-2.5 top-1/2 -translate-y-1/2 text-mist-500 transition duration-200 ease-settle hover:text-white"
                    >
                      <X className="h-3.5 w-3.5" />
                    </button>
                  )}
                </div>
                <button
                  type="button"
                  onClick={() => setDesc((d) => !d)}
                  className="inline-flex h-9 items-center gap-1.5 rounded-full bg-white/[0.06] px-3.5 text-xs font-medium text-mist-300 ring-1 ring-white/10 transition duration-200 ease-settle active:scale-[0.97] active:duration-100 hover:bg-white/10 hover:text-white"
                >
                  <ArrowUpDown className="h-3.5 w-3.5" />
                  {desc ? 'Newest first' : 'Oldest first'}
                </button>
              </div>
            </div>

            <div className="mt-3 flex flex-wrap items-center justify-between gap-3 border-t border-white/5 pt-3">
              <div className="flex items-center gap-1 rounded-full bg-white/[0.03] p-1 ring-1 ring-white/5">
                {statusFilters.map(({ key, label, count }) => {
                  const active = statusFilter === key
                  return (
                    <button
                      key={key}
                      type="button"
                      onClick={() => setStatusFilter(key)}
                      className={cx(
                        'rounded-full px-3 py-1 text-xs font-medium transition duration-200 ease-settle',
                        active ? 'bg-white text-ink-950' : 'text-mist-300 hover:text-white',
                      )}
                    >
                      {label}
                      <span className={cx('ml-1 tabular-nums', active ? 'text-ink-950/60' : 'text-mist-500')}>
                        {count}
                      </span>
                    </button>
                  )
                })}
              </div>

              <div
                className="flex items-center gap-1 rounded-full bg-white/[0.03] p-1 ring-1 ring-white/5"
                role="group"
                aria-label="Episode layout"
              >
                <button
                  type="button"
                  onClick={() => setView('grid')}
                  aria-pressed={view === 'grid'}
                  aria-label="Grid view"
                  className={cx(
                    'flex h-9 w-9 items-center justify-center rounded-full transition duration-200 ease-settle active:scale-[0.97] active:duration-100',
                    view === 'grid' ? 'bg-white text-ink-950' : 'text-mist-400 hover:text-white',
                  )}
                >
                  <LayoutGrid className="h-4 w-4" />
                </button>
                <button
                  type="button"
                  onClick={() => setView('list')}
                  aria-pressed={view === 'list'}
                  aria-label="List view"
                  className={cx(
                    'flex h-9 w-9 items-center justify-center rounded-full transition duration-200 ease-settle active:scale-[0.97] active:duration-100',
                    view === 'list' ? 'bg-white text-ink-950' : 'text-mist-400 hover:text-white',
                  )}
                >
                  <List className="h-4 w-4" />
                </button>
              </div>
            </div>

            <div className="mt-5">
              {error ? (
                <ErrorNote message={error} onRetry={() => setNonce((n) => n + 1)} />
              ) : loading ? (
                <div className="grid grid-cols-1 gap-3 sm:grid-cols-2 lg:grid-cols-3 xl:grid-cols-4">
                  {Array.from({ length: 12 }).map((_, i) => (
                    <div key={i} className="skeleton h-[158px] rounded-2xl" />
                  ))}
                </div>
              ) : visible.length === 0 ? (
                <div className="flex flex-col items-center gap-2 rounded-2xl bg-white/[0.02] px-4 py-10 text-center">
                  <SearchX className="h-6 w-6 text-mist-500" />
                  <p className="text-sm text-mist-400">
                    {filter || statusFilter !== 'all'
                      ? 'No episodes match these filters.'
                      : 'No episodes available on this source. Try another source tab.'}
                  </p>
                </div>
              ) : view === 'grid' ? (
                <div className="grid grid-cols-1 gap-3 sm:grid-cols-2 lg:grid-cols-3 xl:grid-cols-4">
                  {paged.map((ep, i) => (
                    <EpisodeTile
                      key={ep.id}
                      ep={ep}
                      pct={watched.get(ep.id)}
                      isContinue={history?.episodeId === ep.id}
                      delay={Math.min(i, 12) * 28}
                      onPlay={() => playEpisode(ep)}
                    />
                  ))}
                </div>
              ) : (
                <div className="flex flex-col overflow-hidden rounded-xl ring-1 ring-white/5">
                  {paged.map((ep, i) => (
                    <EpisodeRow
                      key={ep.id}
                      ep={ep}
                      pct={watched.get(ep.id)}
                      isContinue={history?.episodeId === ep.id}
                      delay={Math.min(i, 16) * 20}
                      bordered={i > 0}
                      onPlay={() => playEpisode(ep)}
                    />
                  ))}
                </div>
              )}
              {!error && !loading && visible.length > 0 && (
                <div className="mt-4 flex flex-wrap items-center justify-between gap-3">
                  <div className="flex flex-wrap items-center gap-3">
                    <p className="text-xs text-mist-500">
                      Showing {(safePage - 1) * PAGE_SIZE + 1}–
                      {Math.min(safePage * PAGE_SIZE, visible.length)} of {visible.length} episodes
                    </p>
                    {pageCount > 1 && (
                      <form onSubmit={jumpToEpisode} className="flex items-center gap-1.5">
                        <input
                          type="number"
                          inputMode="numeric"
                          value={jumpValue}
                          onChange={(e) => setJumpValue(e.target.value)}
                          placeholder="Ep #"
                          aria-label="Jump to episode"
                          className="h-8 w-16 rounded-full bg-white/[0.06] px-3 text-xs text-mist-100 outline-none ring-1 ring-white/10 transition duration-200 ease-settle placeholder:text-mist-500 focus:ring-iris-400/60"
                        />
                        <button
                          type="submit"
                          className="h-8 rounded-full bg-white/[0.06] px-3 text-xs font-medium text-mist-200 ring-1 ring-white/10 transition duration-200 ease-settle active:scale-[0.97] active:duration-100 hover:bg-white/10 hover:text-white"
                        >
                          Go
                        </button>
                      </form>
                    )}
                  </div>
                  {pageCount > 1 && (
                    <div className="flex items-center gap-1.5 rounded-full bg-white/[0.03] p-1 ring-1 ring-white/5">
                      <button
                        type="button"
                        disabled={safePage <= 1}
                        onClick={() => changePage(safePage - 1)}
                        className="inline-flex h-8 items-center gap-1 rounded-full px-3.5 text-xs font-medium text-mist-200 transition duration-200 ease-settle active:scale-[0.97] active:duration-100 hover:bg-white/10 hover:text-white disabled:opacity-35"
                      >
                        <ChevronLeft className="h-3.5 w-3.5" />
                        Previous
                      </button>
                      <span className="px-2 text-xs tabular-nums text-mist-400">
                        Page {safePage} / {pageCount}
                      </span>
                      <button
                        type="button"
                        disabled={safePage >= pageCount}
                        onClick={() => changePage(safePage + 1)}
                        className="inline-flex h-8 items-center gap-1 rounded-full px-3.5 text-xs font-medium text-mist-200 transition duration-200 ease-settle active:scale-[0.97] active:duration-100 hover:bg-white/10 hover:text-white disabled:opacity-35"
                      >
                        Next
                        <ChevronRight className="h-3.5 w-3.5" />
                      </button>
                    </div>
                  )}
                </div>
              )}
            </div>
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
