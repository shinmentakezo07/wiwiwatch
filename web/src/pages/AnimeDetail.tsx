import { useEffect, useMemo, useRef, useState } from 'react'
import { Link, useLocation, useNavigate, useParams, useSearchParams } from 'react-router-dom'
import {
  ArrowLeft,
  ArrowUpDown,
  Bookmark,
  BookmarkCheck,
  CalendarDays,
  Check,
  CheckCircle2,
  ChevronDown,
  ChevronLeft,
  ChevronRight,
  Circle,
  Clapperboard,
  Globe2,
  Layers,
  LayoutGrid,
  List,
  Play,
  Radio,
  RotateCw,
  Search,
  SearchX,
  Share2,
  X,
} from 'lucide-react'
import { Poster } from '../components/AnimeCard'
import { RelatedTitles } from '../components/RelatedTitles'
import { Button, ErrorNote } from '../components/ui'
import { api } from '../lib/api'
import { hydrateItem, usableItem } from '../lib/hydrate'
import {
  clearProgress,
  historyToEpisode,
  inWatchlist,
  loadAnimeMeta,
  loadHistory,
  loadProgressMap,
  markWatched,
  saveAnimeMeta,
  toggleWatchlist,
  userReady,
} from '../lib/storage'
import type { Episode, UnifiedResult } from '../lib/types'
import {
  STREAMING_PROVIDERS,
  cx,
  formatStatus,
  isDataProvider,
  isKnownProvider,
  isRetryableError,
  orderedProviders,
  plainText,
  providerMeta,
} from '../lib/utils'
import { toUnifiedResult } from '../lib/validate'
import { NotFound } from './NotFound'

type EpisodeView = 'grid' | 'list'
type StatusFilter = 'all' | 'unwatched' | 'inprogress' | 'watched'
type EpProgress = { pct: number; watched: boolean; inProgress: boolean }
type CopyState = 'idle' | 'copied' | 'failed'
type MetaPatch = {
  format?: string
  status?: string
  year?: number
  episodes?: number
  description?: string
  genres?: string[]
}

const PAGE_SIZE = 50
const RANGE_SIZE = 50
const WATCHED_PCT = 95

function formatTime(total: number): string {
  const s = Math.max(0, Math.floor(total))
  const h = Math.floor(s / 3600)
  const m = Math.floor((s % 3600) / 60)
  const sec = s % 60
  return h > 0
    ? `${h}:${String(m).padStart(2, '0')}:${String(sec).padStart(2, '0')}`
    : `${m}:${String(sec).padStart(2, '0')}`
}

// titleKey mirrors the gateway's canonical grouping key closely enough to
// accept "2nd Season" / "S2" / "(Dub)" spelling differences when matching
// enriched metadata against the opened title.
function titleKey(s: string): string {
  return s
    .toLowerCase()
    .replace(/&/g, ' and ')
    .replace(/\((?:dub|sub|tv|uncensored|uncut|english|japanese|multi\s*sub|multi\s*dub)\)/g, ' ')
    .replace(/\b([0-9]+)(?:st|nd|rd|th)\s+season\b/g, 'season $1')
    .replace(/\bs([0-9]{1,2})\b/g, 'season $1')
    .replace(/[^a-z0-9]+/g, ' ')
    .trim()
}

function chunkStart(number: number): number {
  if (!Number.isFinite(number) || number < 1) return 1
  return Math.floor((number - 1) / RANGE_SIZE) * RANGE_SIZE + 1
}

function filterEpisodes(
  list: Episode[],
  filter: string,
  statusFilter: StatusFilter,
  progress: Map<string, EpProgress>,
  desc: boolean,
): Episode[] {
  const f = filter.trim().toLowerCase()
  let out = f
    ? list.filter((ep) => ep.title.toLowerCase().includes(f) || String(ep.number).includes(f))
    : list
  if (statusFilter !== 'all') {
    out = out.filter((ep) => {
      const p = progress.get(ep.id)
      if (statusFilter === 'watched') return Boolean(p?.watched)
      if (statusFilter === 'inprogress') return Boolean(p?.inProgress)
      return !p
    })
  }
  return [...out].sort((a, b) => (desc ? b.number - a.number : a.number - b.number))
}

function pageWindow(current: number, total: number): Array<number | 'gap'> {
  if (total <= 7) return Array.from({ length: total }, (_, i) => i + 1)
  const wanted = new Set<number>([1, total, current - 1, current, current + 1])
  const nums = [...wanted].filter((n) => n >= 1 && n <= total).sort((a, b) => a - b)
  const out: Array<number | 'gap'> = []
  nums.forEach((n, i) => {
    if (i > 0 && n - nums[i - 1] > 1) out.push('gap')
    out.push(n)
  })
  return out
}

function scrollToEpisodes() {
  const reduce = window.matchMedia('(prefers-reduced-motion: reduce)').matches
  requestAnimationFrame(() => {
    document
      .getElementById('episodes')
      ?.scrollIntoView({ behavior: reduce ? 'auto' : 'smooth', block: 'start' })
  })
}

async function copyText(text: string): Promise<boolean> {
  try {
    if (navigator.clipboard?.writeText) {
      await navigator.clipboard.writeText(text)
      return true
    }
  } catch {
    // Permission denied or insecure context — fall back to execCommand.
  }
  try {
    const ta = document.createElement('textarea')
    ta.value = text
    ta.setAttribute('readonly', '')
    ta.style.position = 'fixed'
    ta.style.top = '-1000px'
    ta.style.opacity = '0'
    document.body.appendChild(ta)
    ta.focus()
    ta.select()
    ta.setSelectionRange(0, text.length)
    const ok = document.execCommand('copy')
    document.body.removeChild(ta)
    return ok
  } catch {
    return false
  }
}

// EpisodeTile renders one card in the grid layout. The thumbnail load state is
// local so a broken image on one episode never affects its siblings.
function EpisodeTile({
  ep,
  progress,
  isNextUp,
  delay,
  playDisabled,
  onPlay,
  onToggleWatched,
}: {
  ep: Episode
  progress?: EpProgress
  isNextUp: boolean
  delay: number
  playDisabled?: boolean
  onPlay: () => void
  onToggleWatched: () => void
}) {
  const [failedSrc, setFailedSrc] = useState<string | null>(null)
  const showThumb = Boolean(ep.image) && failedSrc !== ep.image
  const watched = Boolean(progress?.watched)
  const pct = progress?.pct ?? 0
  const label = ep.title || `Episode ${ep.number}`

  return (
    <div
      style={{ animationDelay: `${delay}ms` }}
      className={cx(
        'group relative flex animate-fade-up flex-col overflow-hidden rounded-2xl ring-1 transition duration-200 ease-settle hover:-translate-y-0.5 hover:shadow-xl hover:shadow-black/30 active:scale-[0.99]',
        isNextUp
          ? 'bg-iris-500/10 ring-iris-400/40 hover:ring-iris-400/60'
          : 'bg-white/[0.03] ring-white/5 hover:bg-white/[0.06] hover:ring-white/15',
      )}
    >
      <button
        type="button"
        onClick={onPlay}
        disabled={playDisabled}
        title={playDisabled ? 'No streaming source available' : undefined}
        aria-label={ep.title ? `Play episode ${ep.number}: ${ep.title}` : `Play episode ${ep.number}`}
        className="relative flex w-full flex-col text-left disabled:cursor-not-allowed disabled:opacity-60"
      >
        <span className="relative block aspect-video w-full overflow-hidden bg-ink-900">
          {showThumb ? (
            <img
              src={ep.image}
              alt=""
              aria-hidden
              loading="lazy"
              onError={() => setFailedSrc(ep.image ?? null)}
              className="absolute inset-0 h-full w-full object-cover transition duration-500 ease-settle group-hover:scale-[1.05]"
            />
          ) : (
            <span className="flex h-full w-full items-center justify-center bg-gradient-to-br from-white/[0.07] via-iris-500/[0.05] to-transparent font-display text-2xl font-extrabold text-mist-500">
              {ep.number || '–'}
            </span>
          )}
          <span className="absolute left-2 top-2 rounded-full bg-ink-950/80 px-2 py-0.5 font-display text-[11px] font-bold text-white ring-1 ring-white/15 backdrop-blur">
            Ep {ep.number || '–'}
          </span>
          {isNextUp && (
            <span className="absolute right-2 top-2 rounded-full bg-iris-400 px-2 py-0.5 text-[10px] font-bold uppercase tracking-wide text-ink-950 shadow-lg shadow-iris-500/40">
              Up next
            </span>
          )}
          {progress?.inProgress && (
            <span className="absolute bottom-2 right-2 rounded-full bg-ink-950/80 px-1.5 py-0.5 text-[10px] font-semibold tabular-nums text-iris-200 ring-1 ring-white/10 backdrop-blur">
              {pct}%
            </span>
          )}
          {watched && (
            <span className="absolute bottom-2 right-2 inline-flex items-center gap-1 rounded-full bg-mint-500/20 px-1.5 py-0.5 text-[10px] font-semibold text-mint-200 ring-1 ring-mint-400/30 backdrop-blur">
              <Check className="h-3 w-3" />
              Watched
            </span>
          )}
          <span
            aria-hidden
            className="absolute inset-0 flex items-center justify-center bg-ink-950/0 transition duration-200 ease-settle group-hover:bg-ink-950/35"
          >
            <span className="flex h-10 w-10 scale-90 items-center justify-center rounded-full bg-white/90 text-ink-950 opacity-0 shadow-lg transition duration-200 ease-settle group-hover:scale-100 group-hover:opacity-100">
              <Play className="h-4 w-4 translate-x-0.5 fill-current" />
            </span>
          </span>
          {progress && (
            <span className="absolute inset-x-0 bottom-0 h-1 bg-white/10">
              <span
                className={cx(
                  'block h-full transition-[width] duration-500 ease-settle',
                  watched ? 'bg-mint-400' : 'bg-gradient-to-r from-iris-400 to-iris-300',
                )}
                style={{ width: `${watched ? 100 : pct}%` }}
              />
            </span>
          )}
        </span>
        <span className="flex min-w-0 items-center gap-2 py-2.5 pl-3 pr-11">
          <span className="min-w-0 flex-1">
            <span className="block truncate text-sm font-medium text-mist-100 group-hover:text-white">
              {label}
            </span>
            <span className="mt-0.5 block truncate text-[11px] text-mist-500">
              {watched
                ? 'Watched'
                : progress?.inProgress
                  ? `${pct}% watched`
                  : `Episode ${ep.number || '–'}`}
            </span>
          </span>
          {watched ? (
            <Check className="h-4 w-4 shrink-0 text-mint-400" />
          ) : (
            <Play className="h-3 w-3 shrink-0 fill-current text-mist-500 transition duration-200 ease-settle group-hover:text-white" />
          )}
        </span>
      </button>
      <button
        type="button"
        onClick={onToggleWatched}
        aria-pressed={watched}
        aria-label={
          watched
            ? `Mark episode ${ep.number} as unwatched`
            : `Mark episode ${ep.number} as watched`
        }
        title={watched ? 'Mark unwatched' : 'Mark watched'}
        className={cx(
          'absolute bottom-2 right-2 flex h-7 w-7 items-center justify-center rounded-full ring-1 transition duration-200 ease-settle active:scale-90',
          watched
            ? 'bg-mint-500/15 text-mint-300 ring-mint-400/30 hover:bg-mint-500/25'
            : 'bg-white/[0.04] text-mist-400 ring-white/10 hover:bg-white/10 hover:text-white hover:ring-white/25',
        )}
      >
        {watched ? <CheckCircle2 className="h-4 w-4" /> : <Circle className="h-4 w-4" />}
      </button>
    </div>
  )
}

// EpisodeRow renders one dense list row with the same self-contained
// thumbnail fallback behavior as EpisodeTile.
function EpisodeRow({
  ep,
  progress,
  isNextUp,
  delay,
  bordered,
  playDisabled,
  onPlay,
  onToggleWatched,
}: {
  ep: Episode
  progress?: EpProgress
  isNextUp: boolean
  delay: number
  bordered: boolean
  playDisabled?: boolean
  onPlay: () => void
  onToggleWatched: () => void
}) {
  const [failedSrc, setFailedSrc] = useState<string | null>(null)
  const showThumb = Boolean(ep.image) && failedSrc !== ep.image
  const watched = Boolean(progress?.watched)
  const pct = progress?.pct ?? 0
  const label = ep.title || `Episode ${ep.number}`

  return (
    <div
      style={{ animationDelay: `${delay}ms` }}
      className={cx(
        'group relative flex animate-fade-up items-center gap-1 pr-2 transition duration-200 ease-settle sm:gap-2 sm:pr-3',
        bordered && 'border-t border-white/5',
        isNextUp
          ? 'bg-iris-500/10 hover:bg-iris-500/15'
          : 'bg-white/[0.02] hover:bg-white/[0.06]',
      )}
    >
      <button
        type="button"
        onClick={onPlay}
        disabled={playDisabled}
        title={playDisabled ? 'No streaming source available' : undefined}
        aria-label={ep.title ? `Play episode ${ep.number}: ${ep.title}` : `Play episode ${ep.number}`}
        className="relative flex min-w-0 flex-1 items-center gap-2.5 px-3 py-2.5 text-left disabled:cursor-not-allowed disabled:opacity-60 sm:gap-3 sm:px-3.5"
      >
        {progress && (
          <span
            aria-hidden
            className={cx(
              'absolute inset-y-0 left-0 transition-[width] duration-500 ease-settle',
              watched ? 'bg-mint-500/10' : 'bg-iris-500/10',
            )}
            style={{ width: `${watched ? 100 : pct}%` }}
          />
        )}
        <span className="relative h-10 w-16 shrink-0 overflow-hidden rounded-lg bg-ink-900 ring-1 ring-white/10 transition duration-200 ease-settle group-hover:ring-white/25 sm:h-11 sm:w-[72px]">
          {showThumb ? (
            <img
              src={ep.image}
              alt=""
              aria-hidden
              loading="lazy"
              onError={() => setFailedSrc(ep.image ?? null)}
              className="h-full w-full object-cover"
            />
          ) : (
            <span className="flex h-full w-full items-center justify-center bg-gradient-to-br from-white/[0.06] to-transparent font-display text-sm font-extrabold text-mist-500">
              {ep.number || '–'}
            </span>
          )}
          {progress && (
            <span className="absolute inset-x-0 bottom-0 h-0.5 bg-white/10">
              <span
                className={cx('block h-full', watched ? 'bg-mint-400' : 'bg-iris-300')}
                style={{ width: `${watched ? 100 : pct}%` }}
              />
            </span>
          )}
        </span>
        <span className="relative w-7 shrink-0 text-center font-display text-xs font-bold tabular-nums text-mist-400 sm:w-8">
          {ep.number || '–'}
        </span>
        <span className="relative min-w-0 flex-1">
          <span className="block truncate text-sm font-medium text-mist-100 group-hover:text-white">
            {label}
          </span>
          <span className="mt-0.5 flex items-center gap-2 text-[11px] text-mist-500">
            {watched ? (
              <span className="inline-flex items-center gap-1 text-mint-300">
                <Check className="h-3 w-3" />
                Watched
              </span>
            ) : progress?.inProgress ? (
              <span className="text-iris-200">{pct}% watched</span>
            ) : (
              <span>Episode {ep.number || '–'}</span>
            )}
            {isNextUp && <span className="font-semibold text-iris-300">Up next</span>}
          </span>
        </span>
        {watched ? (
          <Check className="relative h-4 w-4 shrink-0 text-mint-400" />
        ) : (
          <Play className="relative h-3.5 w-3.5 shrink-0 fill-current text-mist-500 transition duration-200 ease-settle group-hover:text-white" />
        )}
      </button>
      <button
        type="button"
        onClick={onToggleWatched}
        aria-pressed={watched}
        aria-label={
          watched
            ? `Mark episode ${ep.number} as unwatched`
            : `Mark episode ${ep.number} as watched`
        }
        title={watched ? 'Mark unwatched' : 'Mark watched'}
        className={cx(
          'relative flex h-8 w-8 shrink-0 items-center justify-center rounded-full ring-1 transition duration-200 ease-settle active:scale-90',
          watched
            ? 'bg-mint-500/15 text-mint-300 ring-mint-400/30 hover:bg-mint-500/25'
            : 'bg-white/[0.04] text-mist-400 ring-white/10 hover:bg-white/10 hover:text-white hover:ring-white/25',
        )}
      >
        {watched ? <CheckCircle2 className="h-4 w-4" /> : <Circle className="h-4 w-4" />}
      </button>
    </div>
  )
}

// EpisodeSkeletons mirrors the active grid or list layout while episodes load.
function EpisodeSkeletons({ view }: { view: EpisodeView }) {
  if (view === 'list') {
    return (
      <div className="flex flex-col overflow-hidden rounded-xl ring-1 ring-white/5" aria-hidden>
        {Array.from({ length: 8 }).map((_, i) => (
          <div
            key={i}
            className={cx('flex items-center gap-3 px-3.5 py-2.5', i > 0 && 'border-t border-white/5')}
          >
            <div className="skeleton h-11 w-[72px] shrink-0 rounded-lg" />
            <div className="skeleton h-3 w-6 shrink-0 rounded-full" />
            <div className="skeleton h-3.5 flex-1 rounded-full" />
            <div className="skeleton h-7 w-7 shrink-0 rounded-full" />
          </div>
        ))}
      </div>
    )
  }
  return (
    <div
      className="grid grid-cols-1 gap-3 sm:grid-cols-2 lg:grid-cols-3 xl:grid-cols-4"
      aria-hidden
    >
      {Array.from({ length: 12 }).map((_, i) => (
        <div key={i} className="overflow-hidden rounded-2xl bg-white/[0.02] ring-1 ring-white/5">
          <div className="skeleton aspect-video w-full" />
          <div className="flex items-center gap-2 px-3 py-3">
            <div className="skeleton h-3.5 flex-1 rounded-full" />
            <div className="skeleton h-7 w-7 shrink-0 rounded-full" />
          </div>
        </div>
      ))}
    </div>
  )
}

const MATCH_TTL_MS = 5 * 60 * 1000
const MATCH_CACHE_MAX = 100
const matchCache = new Map<string, { at: number; promise: Promise<UnifiedResult | null> }>()

// loadMatch shares one /api/match request per title across StrictMode double
// effects and remounts; failures clear the entry so a later visit retries.
function loadMatch(title: string): Promise<UnifiedResult | null> {
  const now = Date.now()
  const cached = matchCache.get(title)
  if (cached && now - cached.at < MATCH_TTL_MS) return cached.promise
  const entry: { at: number; promise: Promise<UnifiedResult | null> } = {
    at: now,
    promise: Promise.resolve(null),
  }
  entry.promise = api
    .match(title, { providers: STREAMING_PROVIDERS })
    .then((res) => res.match)
    .catch((err: unknown) => {
      if (matchCache.get(title) === entry) matchCache.delete(title)
      throw err
    })
  matchCache.delete(title)
  matchCache.set(title, entry)
  while (matchCache.size > MATCH_CACHE_MAX) {
    const oldest = matchCache.keys().next().value
    if (oldest === undefined) break
    matchCache.delete(oldest)
  }
  return entry.promise
}

export function AnimeDetail() {
  const { provider = '', id = '' } = useParams()
  const location = useLocation()
  const navigate = useNavigate()
  const [searchParams, setSearchParams] = useSearchParams()
  const routeKey = `${provider}:${id}`
  const detailPath = `/anime/${encodeURIComponent(provider)}/${encodeURIComponent(id)}`
  const validProvider = isKnownProvider(provider)
  const dataOnly = isDataProvider(provider)
  const stateItem = useMemo(() => {
    const raw = (location.state as { item?: unknown } | null)?.item
    const parsed = toUnifiedResult(raw)
    if (!parsed) return undefined
    const entry = parsed.providers[provider]
    if (!entry || entry.id !== id) return undefined
    return parsed
  }, [location.state, provider, id])

  // Direct URL visits (pasted links) carry no router state or saved meta, so
  // hydrate the title from history or a search-by-id lookup.
  const [hydratedState, setHydratedState] = useState<{ key: string; item: UnifiedResult } | null>(
    null,
  )
  const hydrated = hydratedState?.key === routeKey ? hydratedState.item : null
  const [hydrateSettledKey, setHydrateSettledKey] = useState('')
  const item = useMemo<UnifiedResult | null>(() => {
    const candidates: Array<UnifiedResult | null> = [
      stateItem ?? null,
      loadAnimeMeta(provider, id),
      hydrated,
    ]
    const usable = candidates.find((candidate) => usableItem(candidate, id))
    if (usable) return usable
    return candidates.find((candidate): candidate is UnifiedResult => candidate !== null) ?? null
  }, [stateItem, provider, id, hydrated])
  const hydrationPending = !item && hydrateSettledKey !== routeKey

  const [userTick, setUserTick] = useState(0)

  // Metadata enrichment for cards opened from streaming providers that lack
  // synopsis/genres/format/status/year/episode count. Never overwrites values
  // already present on the opened result.
  const metaKey = item ? item.normalizedTitle || titleKey(item.title) : ''
  const [enrichedState, setEnrichedState] = useState<{ key: string; meta: MetaPatch } | null>(null)
  const enriched = enrichedState?.key === metaKey ? enrichedState.meta : null

  const result = item?.providers[provider]
  const slug = result?.slug
  const title = item?.title || result?.title || id
  const displayTitle = title === id && hydrationPending ? 'Loading title…' : title
  const episodeTitle = !hydrationPending && title !== id ? title : undefined
  const image = item?.image || result?.image
  const format = item?.format || result?.format || enriched?.format
  const status = item?.status || result?.status || enriched?.status
  const year = item?.year || result?.year || enriched?.year
  const description = item?.description || result?.description || enriched?.description || ''
  const genres = item?.genres?.length
    ? item.genres
    : result?.genres?.length
      ? result.genres
      : (enriched?.genres ?? [])

  const metaItem = useMemo<UnifiedResult | null>(() => {
    if (!item) return null
    if (!enriched) return item
    return {
      ...item,
      format: item.format || enriched.format,
      status: item.status || enriched.status,
      year: item.year || enriched.year,
      episodes: item.episodes || enriched.episodes,
      description: item.description || enriched.description,
      genres: item.genres?.length ? item.genres : enriched.genres,
    }
  }, [item, enriched])

  // anilist/jikan are metadata-only: never offer them as watch sources.
  // Streaming sources are looked up across the streaming providers and merged
  // into the watch tabs so every provider that carries the title is selectable
  // — including on a data-provider page opened from a single-source card.
  const itemTitle = item?.title ?? ''
  const [matchResult, setMatchResult] = useState<{
    title: string
    match: UnifiedResult | null
  } | null>(null)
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
  const hasAllStreaming = useMemo(
    () => Boolean(item && STREAMING_PROVIDERS.every((name) => Boolean(item.providers[name]))),
    [item],
  )
  const sourcesLoading = dataOnly && (item ? matchPending : hydrationPending)
  const awaitingHydration = dataOnly && !item && hydrateSettledKey !== routeKey
  const playDisabled = dataOnly && (sourcesLoading || tabs.length === 0)

  const [episodesState, setEpisodesState] = useState<{ key: string; list: Episode[] }>({
    key: '',
    list: [],
  })
  const [episodesLoading, setEpisodesLoading] = useState(true)
  const [errorState, setErrorState] = useState<{ key: string; message: string } | null>(null)
  const [nonce, setNonce] = useState(0)
  const episodes = episodesState.key === routeKey ? episodesState.list : []
  const loading = episodesLoading || episodesState.key !== routeKey
  const error = errorState?.key === routeKey ? errorState.message : null

  const [descExpanded, setDescExpanded] = useState(false)
  const [pastHero, setPastHero] = useState(false)
  const [jumpValue, setJumpValue] = useState('')
  const [jumpError, setJumpError] = useState<string | null>(null)
  const [copyState, setCopyState] = useState<CopyState>('idle')
  const [watchlistTick, setWatchlistTick] = useState(0)

  const copyTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null)
  const filterTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null)
  const prevRouteRef = useRef(routeKey)
  const enrichedRef = useRef('')

  // URL-backed episode view state so refresh and back/forward restore it.
  const view: EpisodeView = searchParams.get('view') === 'list' ? 'list' : 'grid'
  const desc = searchParams.get('sort') === 'desc'
  const statusParam = searchParams.get('status')
  const statusFilter: StatusFilter =
    statusParam === 'unwatched' || statusParam === 'inprogress' || statusParam === 'watched'
      ? statusParam
      : 'all'
  const filter = searchParams.get('q') ?? ''
  const [filterText, setFilterInput] = useState(filter)
  const pageRaw = Number(searchParams.get('page') ?? '1')
  const page = Number.isInteger(pageRaw) && pageRaw > 0 ? pageRaw : 1
  const rangeRaw = Number(searchParams.get('range') ?? '0')
  const rangeParam = Number.isInteger(rangeRaw) && rangeRaw > 0 ? rangeRaw : null

  /* ---------------- derived episode state ---------------- */

  const progressByEp = useMemo(() => {
    const progress = loadProgressMap(provider)
    const map = new Map<string, EpProgress>()
    for (const ep of episodes) {
      const p = progress.get(ep.id)
      if (!p) continue
      if (p.duration > 0) {
        const pct = Math.min(100, Math.round((p.time / p.duration) * 100))
        if (pct >= WATCHED_PCT) map.set(ep.id, { pct, watched: true, inProgress: false })
        else if (p.time > 5) map.set(ep.id, { pct, watched: false, inProgress: true })
      } else if (p.time > 5) {
        map.set(ep.id, { pct: 0, watched: false, inProgress: true })
      }
    }
    return map
  }, [episodes, provider, userTick])

  const history = useMemo(
    () => loadHistory().find((h) => h.provider === provider && h.animeId === id),
    [provider, id, userTick],
  )

  const ranges = useMemo(() => {
    const byStart = new Map<number, number>()
    for (const ep of episodes) {
      if (!Number.isFinite(ep.number) || ep.number < 1) continue
      const start = chunkStart(ep.number)
      if (ep.number > (byStart.get(start) ?? 0)) byStart.set(start, ep.number)
    }
    return Array.from(byStart.entries())
      .sort((a, b) => a[0] - b[0])
      .map(([start, end]) => ({ start, end }))
  }, [episodes])

  const validRange =
    rangeParam !== null && ranges.some((r) => r.start === rangeParam) ? rangeParam : null

  const visible = useMemo(() => {
    const scoped =
      validRange === null ? episodes : episodes.filter((ep) => chunkStart(ep.number) === validRange)
    return filterEpisodes(scoped, filter, statusFilter, progressByEp, desc)
  }, [episodes, validRange, filter, statusFilter, progressByEp, desc])

  const pageCount = Math.max(1, Math.ceil(visible.length / PAGE_SIZE))
  const safePage = Math.min(page, pageCount)
  const paged = visible.slice((safePage - 1) * PAGE_SIZE, safePage * PAGE_SIZE)

  const watchedCount = useMemo(
    () => episodes.reduce((n, ep) => n + (progressByEp.get(ep.id)?.watched ? 1 : 0), 0),
    [episodes, progressByEp],
  )
  const inProgressCount = useMemo(
    () => episodes.reduce((n, ep) => n + (progressByEp.get(ep.id)?.inProgress ? 1 : 0), 0),
    [episodes, progressByEp],
  )
  const unwatchedCount = episodes.length - watchedCount - inProgressCount
  const watchedPct = episodes.length > 0 ? Math.round((watchedCount / episodes.length) * 100) : 0
  const allWatched = episodes.length > 0 && watchedCount === episodes.length

  const orderedAsc = useMemo(() => [...episodes].sort((a, b) => a.number - b.number), [episodes])
  const startEpisode = orderedAsc[0]
  const firstInProgress = useMemo(
    () => orderedAsc.find((ep) => progressByEp.get(ep.id)?.inProgress),
    [orderedAsc, progressByEp],
  )
  const firstUntouched = useMemo(
    () => orderedAsc.find((ep) => !progressByEp.has(ep.id)),
    [orderedAsc, progressByEp],
  )
  const firstUnwatched = firstInProgress ?? firstUntouched
  const continueEpisode = useMemo(() => {
    if (!history) return null
    const known = progressByEp.get(history.episodeId)
    if (known?.watched) return null
    if (!known) {
      const raw = loadProgressMap(provider).get(history.episodeId)
      if (raw && raw.duration > 0 && (raw.time / raw.duration) * 100 >= WATCHED_PCT) return null
    }
    return episodes.find((ep) => ep.id === history.episodeId) ?? historyToEpisode(history)
  }, [history, episodes, progressByEp, provider])
  const nextUp = continueEpisode ?? firstUnwatched ?? startEpisode ?? undefined
  const isContinue = Boolean(continueEpisode)
  const nextUpProgress = nextUp ? progressByEp.get(nextUp.id) : undefined
  const nextUpResume = Boolean(nextUpProgress?.inProgress)
  const continuePct =
    history && history.duration > 0
      ? Math.min(100, Math.round((history.progress / history.duration) * 100))
      : null
  const totalEpisodes = item?.episodes || result?.episodes || enriched?.episodes || episodes.length

  let contextLabel = ''
  if (continueEpisode && history) {
    contextLabel =
      continuePct !== null
        ? `Resume at ${formatTime(history.progress)} · ${continuePct}%`
        : 'Pick up where you left off'
  } else if (nextUp) {
    if (allWatched) {
      contextLabel = `All ${episodes.length} episodes watched — start over from episode ${nextUp.number}`
    } else if (nextUpResume && nextUpProgress) {
      contextLabel = `Up next · Episode ${nextUp.number} · ${nextUpProgress.pct}% watched`
    } else if (watchedCount > 0) {
      contextLabel = `Up next · ${watchedCount} of ${episodes.length} watched`
    } else {
      contextLabel = `Up next · Episode ${nextUp.number}${totalEpisodes ? ` of ${totalEpisodes}` : ''}`
    }
  }

  const stickyContext = continueEpisode
    ? `Episode ${continueEpisode.number}${continuePct !== null ? ` · ${continuePct}%` : ''}`
    : nextUp
      ? nextUpResume && nextUpProgress
        ? `Episode ${nextUp.number} · ${nextUpProgress.pct}%`
        : `Up next · Episode ${nextUp.number}${watchedCount > 0 ? ` · ${watchedCount}/${episodes.length} watched` : ''}`
      : ''

  const plainDescription = useMemo(() => plainText(description), [description])
  const isLongDescription = plainDescription.length > 260
  const inList = useMemo(
    () => inWatchlist(provider, id),
    [provider, id, userTick, watchlistTick],
  )

  type Chip = { icon: typeof Clapperboard; label: string; pulse?: boolean }
  const chipItems: Chip[] = [
    format ? { icon: Clapperboard, label: format } : null,
    year ? { icon: CalendarDays, label: String(year) } : null,
    status
      ? { icon: Radio, label: formatStatus(status), pulse: /releas|ongoing/i.test(status) }
      : null,
    totalEpisodes
      ? { icon: Layers, label: `${totalEpisodes} ${totalEpisodes === 1 ? 'episode' : 'episodes'}` }
      : null,
    {
      icon: Globe2,
      label: sourcesLoading
        ? 'Finding sources…'
        : `${tabs.length} ${tabs.length === 1 ? 'source' : 'sources'}`,
    },
  ].filter((c): c is Chip => c !== null)

  const statusFilters: { key: StatusFilter; label: string; count: number }[] = [
    { key: 'all', label: 'All', count: episodes.length },
    { key: 'unwatched', label: 'Unwatched', count: unwatchedCount },
    { key: 'inprogress', label: 'In progress', count: inProgressCount },
    { key: 'watched', label: 'Watched', count: watchedCount },
  ]

  /* ---------------- effects ---------------- */

  useEffect(() => {
    if (!validProvider) return
    if (usableItem(item, id)) {
      setHydrateSettledKey(routeKey)
      return
    }
    const ctrl = new AbortController()
    hydrateItem(provider, id, ctrl.signal)
      .then((hit) => {
        if (ctrl.signal.aborted) return
        if (hit) setHydratedState({ key: routeKey, item: hit })
      })
      .catch(() => {
        // No metadata — the page still renders with the raw id as title.
      })
      .finally(() => {
        if (!ctrl.signal.aborted) setHydrateSettledKey(routeKey)
      })
    return () => ctrl.abort()
  }, [validProvider, item, provider, id, routeKey])

  useEffect(() => {
    if (stateItem) saveAnimeMeta(provider, id, stateItem)
  }, [stateItem, provider, id])

  useEffect(() => {
    setFilterInput(filter)
  }, [filter])

  useEffect(() => {
    setJumpError(null)
  }, [filter, statusFilter, validRange, desc])

  useEffect(() => {
    let alive = true
    userReady().then(() => {
      if (alive) setUserTick((t) => t + 1)
    })
    return () => {
      alive = false
    }
  }, [])

  useEffect(() => {
    if (!validProvider || !item) return
    const current = item.providers[provider]
    const missing = {
      description: !(item.description || current?.description),
      genres: !(item.genres?.length || current?.genres?.length),
      format: !(item.format || current?.format),
      status: !(item.status || current?.status),
      year: !(item.year || current?.year),
      episodes: !(item.episodes || current?.episodes),
    }
    if (!Object.values(missing).some(Boolean)) return
    const query = item.title.trim()
    const key = item.normalizedTitle || titleKey(item.title)
    if (!query || !key || query === id || enrichedRef.current === key) return
    const ctrl = new AbortController()
    api
      .search({ q: query, providers: 'anilist,jikan', perPage: 5 }, ctrl.signal)
      .then((res) => {
        if (ctrl.signal.aborted) return
        enrichedRef.current = key
        const qk = titleKey(query)
        const hit = res.results.find((r) => {
          if (item.normalizedTitle && r.normalizedTitle === item.normalizedTitle) return true
          return qk !== '' && titleKey(r.title) === qk
        })
        if (!hit) return
        const providers = Object.values(hit.providers)
        const pick = (field: 'description' | 'format' | 'status'): string | undefined => {
          if (hit[field]) return hit[field]
          for (const p of providers) {
            const v = p[field]
            if (v) return v
          }
          return undefined
        }
        const descValue = pick('description')
        const formatValue = pick('format')
        const statusValue = pick('status')
        const yearValue = hit.year || providers.find((p) => p.year)?.year
        const episodesValue = hit.episodes || providers.find((p) => p.episodes)?.episodes
        const genresValue = hit.genres?.length
          ? hit.genres
          : providers.find((p) => p.genres?.length)?.genres
        const meta: MetaPatch = {}
        if (missing.description && descValue) meta.description = descValue
        if (missing.genres && genresValue?.length) meta.genres = genresValue
        if (missing.format && formatValue) meta.format = formatValue
        if (missing.status && statusValue) meta.status = statusValue
        if (missing.year && yearValue) meta.year = yearValue
        if (missing.episodes && episodesValue) meta.episodes = episodesValue
        if (Object.keys(meta).length > 0) setEnrichedState({ key, meta })
      })
      .catch(() => {
        // Enrichment is best-effort; the page keeps whatever metadata it has.
      })
    return () => ctrl.abort()
  }, [item, provider, id])

  useEffect(() => {
    if (!validProvider || !itemTitle) return
    if (hasAllStreaming) {
      setMatchResult({ title: itemTitle, match: null })
      return
    }
    let active = true
    loadMatch(itemTitle)
      .then((match) => {
        if (active) setMatchResult({ title: itemTitle, match })
      })
      .catch(() => {
        if (active) setMatchResult({ title: itemTitle, match: null })
      })
    return () => {
      active = false
    }
  }, [validProvider, itemTitle, hasAllStreaming])

  useEffect(() => {
    if (!item || !dataOnly) return
    // Data provider: no playback here — jump to the first streaming source once
    // the lookup finds one.
    const first = orderedProviders(Object.keys(providerMap)).find(
      (n) => !isDataProvider(n) && providerMap[n],
    )
    if (!first) return
    const target = providerMap[first]
    const merged: UnifiedResult = { ...(metaItem ?? item), providers: providerMap }
    saveAnimeMeta(first, target.id, merged)
    navigate(`/anime/${encodeURIComponent(first)}/${encodeURIComponent(target.id)}`, {
      state: { item: merged },
      replace: true,
    })
  }, [item, dataOnly, metaItem, providerMap, navigate])

  useEffect(() => {
    if (!validProvider || awaitingHydration) return
    const ctrl = new AbortController()
    setEpisodesLoading(true)
    setErrorState(null)
    setEpisodesState({ key: routeKey, list: [] })
    api
      .episodes(provider, id, { slug, title: episodeTitle }, ctrl.signal)
      .then((res) => {
        if (!ctrl.signal.aborted) setEpisodesState({ key: routeKey, list: res.episodes })
      })
      .catch((e: Error) => {
        if (!ctrl.signal.aborted) setErrorState({ key: routeKey, message: e.message })
      })
      .finally(() => {
        if (!ctrl.signal.aborted) setEpisodesLoading(false)
      })
    return () => ctrl.abort()
  }, [validProvider, awaitingHydration, provider, id, routeKey, slug, episodeTitle, nonce])

  useEffect(() => {
    const onScroll = () => setPastHero(window.scrollY > 320)
    onScroll()
    window.addEventListener('scroll', onScroll, { passive: true })
    return () => window.removeEventListener('scroll', onScroll)
  }, [])

  useEffect(() => {
    if (prevRouteRef.current === routeKey) return
    prevRouteRef.current = routeKey
    setSearchParams(new URLSearchParams(), { replace: true, state: location.state })
    setDescExpanded(false)
    setJumpValue('')
    setJumpError(null)
    setCopyState('idle')
    if (copyTimerRef.current) clearTimeout(copyTimerRef.current)
    copyTimerRef.current = null
    if (filterTimerRef.current) clearTimeout(filterTimerRef.current)
    filterTimerRef.current = null
    setFilterInput('')
  }, [routeKey, setSearchParams, location.state])

  useEffect(() => {
    if (loading || page === safePage) return
    const next = new URLSearchParams(searchParams)
    if (safePage > 1) next.set('page', String(safePage))
    else next.delete('page')
    setSearchParams(next, { replace: true, state: location.state })
  }, [loading, page, safePage, searchParams, setSearchParams, location.state])

  useEffect(() => {
    if (loading || rangeParam === null || validRange !== null) return
    const next = new URLSearchParams(searchParams)
    next.delete('range')
    setSearchParams(next, { replace: true, state: location.state })
  }, [loading, rangeParam, validRange, searchParams, setSearchParams, location.state])

  useEffect(
    () => () => {
      if (copyTimerRef.current) clearTimeout(copyTimerRef.current)
      if (filterTimerRef.current) clearTimeout(filterTimerRef.current)
    },
    [],
  )

  /* ---------------- handlers ---------------- */

  const patchParams = (patch: Record<string, string | null>, replace = false) => {
    setSearchParams(
      (prev) => {
        const next = new URLSearchParams(prev)
        for (const [k, v] of Object.entries(patch)) {
          if (v === null) next.delete(k)
          else next.set(k, v)
        }
        return next
      },
      { replace, state: location.state },
    )
  }

  const cancelFilterTimer = () => {
    if (filterTimerRef.current) {
      clearTimeout(filterTimerRef.current)
      filterTimerRef.current = null
    }
  }

  const setFilterText = (value: string) => {
    setFilterInput(value)
    cancelFilterTimer()
    filterTimerRef.current = setTimeout(() => {
      filterTimerRef.current = null
      patchParams({ q: value || null, page: null }, true)
    }, 250)
  }

  const clearFilter = () => {
    cancelFilterTimer()
    setFilterInput('')
    patchParams({ q: null, page: null }, true)
  }

  const clearAllFilters = () => {
    cancelFilterTimer()
    setFilterInput('')
    patchParams({ q: null, status: null, range: null, page: null }, true)
  }

  const toggleSort = () => patchParams({ sort: desc ? null : 'desc', page: null })

  const changeStatus = (next: StatusFilter) =>
    patchParams({ status: next === 'all' ? null : next, page: null })

  const changeView = (next: EpisodeView) => patchParams({ view: next === 'grid' ? null : next })

  const changeRange = (start: number | null) =>
    patchParams({ range: start === null ? null : String(start), page: null })

  const changePage = (next: number) => {
    const clamped = Math.min(Math.max(next, 1), pageCount)
    if (clamped === safePage) return
    patchParams({ page: clamped > 1 ? String(clamped) : null })
    scrollToEpisodes()
  }

  const jumpToEpisode = (e: React.FormEvent) => {
    e.preventDefault()
    const raw = jumpValue.trim()
    if (!raw) return
    const num = Number(raw)
    if (!Number.isInteger(num)) {
      setJumpError('Enter a whole episode number.')
      return
    }
    const target = episodes.find((ep) => ep.number === num)
    if (!target) {
      let min = Infinity
      let max = -Infinity
      for (const ep of episodes) {
        if (!Number.isFinite(ep.number)) continue
        if (ep.number < min) min = ep.number
        if (ep.number > max) max = ep.number
      }
      if (!Number.isFinite(min) || !Number.isFinite(max)) {
        setJumpError('No episodes are loaded yet.')
      } else {
        setJumpError(`Episode ${num} isn't available here (${min}–${max}).`)
      }
      return
    }
    // An explicit range switches to the target's chunk; the "All" view stays
    // "All" so jump lands on the right page of the full list.
    const nextRange = validRange === null ? null : chunkStart(target.number)
    const scoped =
      nextRange === null ? episodes : episodes.filter((ep) => chunkStart(ep.number) === nextRange)
    const list = filterEpisodes(scoped, filter, statusFilter, progressByEp, desc)
    const idx = list.findIndex((ep) => ep.id === target.id)
    if (idx === -1) {
      setJumpError(`Episode ${num} is hidden by the current search or status filter.`)
      return
    }
    const nextPage = Math.floor(idx / PAGE_SIZE) + 1
    const patch: Record<string, string | null> = { page: nextPage > 1 ? String(nextPage) : null }
    if (nextRange !== validRange) patch.range = nextRange === null ? null : String(nextRange)
    patchParams(patch)
    setJumpValue('')
    setJumpError(null)
    scrollToEpisodes()
  }

  const toggleWatched = (ep: Episode) => {
    if (progressByEp.get(ep.id)?.watched) clearProgress(provider, ep.id)
    else markWatched(provider, ep.id)
    setUserTick((t) => t + 1)
  }

  const currentItem = (): UnifiedResult => {
    if (metaItem) return { ...metaItem, providers: providerMap }
    const fallbackProviders = { ...providerMap }
    fallbackProviders[provider] = {
      ...(fallbackProviders[provider] ?? { id, title }),
      id,
      title,
      image,
      format,
      status,
      year,
      episodes: totalEpisodes,
      description,
      genres,
    }
    return {
      title,
      normalizedTitle: title.toLowerCase(),
      image,
      format,
      status,
      year,
      episodes: totalEpisodes,
      description,
      genres,
      providers: fallbackProviders,
    }
  }

  const playEpisode = (ep: Episode) => {
    if (dataOnly) {
      // Metadata providers can't play — open the first streaming source's
      // detail page instead of bouncing through Watch.
      const first = orderedProviders(Object.keys(providerMap)).find(
        (n) => !isDataProvider(n) && providerMap[n],
      )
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
    const merged: UnifiedResult = { ...(metaItem ?? item), providers: providerMap }
    saveAnimeMeta(next, target.id, merged)
    navigate(`/anime/${encodeURIComponent(next)}/${encodeURIComponent(target.id)}`, {
      state: { item: merged },
    })
  }

  const toggleList = () => {
    toggleWatchlist({ provider, animeId: id, title, image })
    setWatchlistTick((t) => t + 1)
  }

  const copyLink = async () => {
    const ok = await copyText(`${window.location.origin}${window.location.pathname}`)
    setCopyState(ok ? 'copied' : 'failed')
    if (copyTimerRef.current) clearTimeout(copyTimerRef.current)
    copyTimerRef.current = setTimeout(() => setCopyState('idle'), 2000)
  }

  const scrollToTop = () => {
    const reduce = window.matchMedia('(prefers-reduced-motion: reduce)').matches
    window.scrollTo({ top: 0, behavior: reduce ? 'auto' : 'smooth' })
  }

  /* ---------------- render ---------------- */

  if (!validProvider) return <NotFound />

  return (
    <>
      {pastHero && (
        <div
          role="region"
          aria-label="Title actions"
          className="fixed inset-x-0 top-16 z-40 animate-fade-in border-b border-white/10 bg-ink-950/85 shadow-lg shadow-ink-950/40 backdrop-blur-xl"
        >
          <div className="mx-auto flex h-14 w-full max-w-[1440px] items-center gap-2.5 px-4 md:gap-3 md:px-8">
            <a
              href={detailPath}
              onClick={(e) => {
                e.preventDefault()
                scrollToTop()
              }}
              aria-label="Back to title details"
              className="flex min-w-0 flex-1 items-center gap-2.5 rounded-full"
            >
              <span className="h-9 w-9 shrink-0 overflow-hidden rounded-lg ring-1 ring-white/10">
                <Poster src={image} alt="" title={displayTitle} />
              </span>
              <span className="min-w-0">
                <span className="block truncate font-display text-sm font-semibold text-white">
                  {displayTitle}
                </span>
                {stickyContext && !dataOnly && (
                  <span className="block truncate text-[11px] text-mist-400">{stickyContext}</span>
                )}
              </span>
            </a>
            {nextUp && !dataOnly && (
              <Button
                size="sm"
                onClick={() => playEpisode(nextUp)}
                className="shrink-0 bg-gradient-to-r from-iris-300 via-iris-200 to-white text-ink-950 shadow-lg shadow-iris-500/20 hover:shadow-iris-400/30"
              >
                <Play className="h-3.5 w-3.5 translate-x-0.5 fill-current" />
                <span className="hidden sm:inline">
                  {isContinue || nextUpResume
                    ? `Continue ep ${nextUp.number}`
                    : `Start ep ${nextUp.number}`}
                </span>
                <span className="sm:hidden">Ep {nextUp.number}</span>
              </Button>
            )}
          </div>
        </div>
      )}

      <div className="relative isolate overflow-hidden border-b border-white/5">
        {image && (
          <>
            <img
              src={image}
              alt=""
              aria-hidden
              className="animate-kenburns pointer-events-none absolute inset-0 -z-10 h-full w-full scale-110 object-cover opacity-[0.16] grayscale blur-3xl"
            />
            <div
              aria-hidden
              className="pointer-events-none absolute inset-0 -z-10 bg-[radial-gradient(ellipse_75%_55%_at_50%_-5%,rgba(56,189,248,0.10),transparent_60%)]"
            />
            <div
              aria-hidden
              className="pointer-events-none absolute inset-0 -z-10 bg-gradient-to-b from-ink-950/40 via-ink-950/75 to-ink-950"
            />
          </>
        )}
        {!image && (
          <div
            aria-hidden
            className="pointer-events-none absolute inset-0 -z-10 bg-[radial-gradient(ellipse_70%_50%_at_50%_-10%,rgba(56,189,248,0.08),transparent_60%)]"
          />
        )}

        <div className="relative mx-auto w-full max-w-[1440px] px-4 pb-10 pt-5 md:px-8">
          <div className="flex flex-wrap items-center gap-2.5">
            <button
              type="button"
              onClick={() => navigate(-1)}
              className="group inline-flex items-center gap-1.5 rounded-full bg-white/[0.05] px-3 py-1.5 text-sm text-mist-200 ring-1 ring-white/10 backdrop-blur transition duration-200 ease-settle hover:bg-white/10 hover:text-white"
            >
              <ArrowLeft className="h-4 w-4 transition-transform duration-200 ease-settle group-hover:-translate-x-0.5" />
              Back
            </button>
          </div>

          {!item && !hydrationPending && (
            <p className="mt-3 inline-flex items-center gap-2 rounded-full bg-white/[0.06] px-3 py-1 text-xs text-mist-200 ring-1 ring-white/15">
              Details for this title aren't saved — showing episodes from {provider}.
            </p>
          )}

          <div className="mt-5 grid gap-7 md:grid-cols-[200px_minmax(0,1fr)] md:gap-10 lg:grid-cols-[230px_minmax(0,1fr)] lg:gap-12">
            <div className="group relative mx-auto w-40 shrink-0 animate-hero-in sm:w-48 md:mx-0 md:w-full">
              <div
                aria-hidden
                className="absolute -inset-5 rounded-[2.2rem] bg-gradient-to-br from-iris-500/25 via-iris-400/10 to-transparent opacity-80 blur-2xl transition-opacity duration-500 ease-settle group-hover:opacity-100"
              />
              <div className="relative aspect-[2/3] overflow-hidden rounded-3xl bg-ink-800 shadow-[0_30px_70px_-20px_rgba(0,0,0,0.9)] ring-1 ring-white/10 transition duration-500 ease-settle group-hover:-translate-y-1 group-hover:shadow-[0_36px_80px_-18px_rgba(0,0,0,0.95)] group-hover:ring-white/25">
                <Poster src={image} alt={displayTitle} title={displayTitle} loading="eager" />
                <div
                  aria-hidden
                  className="pointer-events-none absolute inset-0 rounded-3xl ring-1 ring-inset ring-white/10"
                />
              </div>
            </div>

            <div className="min-w-0">
              <h1 className="animate-hero-in font-display text-3xl font-extrabold leading-[1.05] tracking-tight text-white drop-shadow-[0_4px_30px_rgba(0,0,0,0.55)] sm:text-4xl lg:text-5xl">
                {displayTitle}
              </h1>

              <div
                className="mt-4 flex animate-fade-up flex-wrap items-center gap-2"
                style={{ animationDelay: '80ms' }}
              >
                {chipItems.map(({ icon: Icon, label, pulse }, i) => (
                  <span
                    key={`${label}-${i}`}
                    className={cx(
                      'inline-flex items-center gap-1.5 rounded-full px-3 py-1 text-xs font-medium ring-1 transition duration-200 ease-settle',
                      pulse
                        ? 'bg-iris-500/10 text-iris-200 ring-iris-400/25'
                        : 'bg-white/[0.06] text-mist-200 ring-white/10 hover:bg-white/10',
                    )}
                  >
                    {pulse ? (
                      <span className="relative flex h-2 w-2 shrink-0">
                        <span className="absolute inline-flex h-full w-full animate-ping rounded-full bg-iris-300 opacity-60" />
                        <span className="relative inline-flex h-2 w-2 rounded-full bg-iris-300" />
                      </span>
                    ) : (
                      <Icon className="h-3.5 w-3.5 shrink-0 text-mist-400" />
                    )}
                    {label}
                  </span>
                ))}
              </div>

              {genres.length > 0 && (
                <div
                  className="mt-3 flex animate-fade-up flex-wrap gap-1.5"
                  style={{ animationDelay: '120ms' }}
                >
                  {genres.map((g) => (
                    <span
                      key={g}
                      className="rounded-full bg-white/[0.04] px-2.5 py-1 text-xs text-mist-300 ring-1 ring-white/10 transition duration-200 ease-settle hover:bg-white/[0.08] hover:text-mist-100 hover:ring-white/20"
                    >
                      {g}
                    </span>
                  ))}
                </div>
              )}

              {description && (
                <div
                  className="mt-4 max-w-3xl animate-fade-up"
                  style={{ animationDelay: '160ms' }}
                >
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
                      aria-expanded={descExpanded}
                      className="mt-1.5 inline-flex items-center gap-1 text-xs font-semibold text-iris-200 transition duration-200 ease-settle hover:text-white"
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

              <div
                className="mt-6 flex animate-fade-up flex-wrap items-center gap-2.5"
                style={{ animationDelay: '200ms' }}
              >
                {!dataOnly &&
                  (nextUp ? (
                    <Button
                      size="md"
                      onClick={() => playEpisode(nextUp)}
                      className="bg-gradient-to-r from-iris-300 via-iris-200 to-white text-ink-950 shadow-xl shadow-iris-500/20 hover:shadow-iris-400/30"
                    >
                      <Play className="h-4 w-4 translate-x-0.5 fill-current" />
                      {isContinue || nextUpResume
                        ? `Continue episode ${nextUp.number}`
                        : `Start episode ${nextUp.number}`}
                    </Button>
                  ) : loading ? (
                    <div className="skeleton h-10 w-48 rounded-full" aria-hidden />
                  ) : null)}

                {!dataOnly && title !== id && (
                  <Button
                    variant="secondary"
                    size="md"
                    aria-pressed={inList}
                    onClick={toggleList}
                    className={cx(
                      inList &&
                        'bg-mint-500/10 text-mint-200 ring-mint-400/25 hover:bg-mint-500/15',
                    )}
                  >
                    {inList ? (
                      <BookmarkCheck className="h-4 w-4" />
                    ) : (
                      <Bookmark className="h-4 w-4" />
                    )}
                    {inList ? 'In list' : 'Add to list'}
                  </Button>
                )}

                <Button
                  variant="secondary"
                  size="md"
                  onClick={copyLink}
                  aria-label="Copy link to this anime"
                >
                  {copyState === 'copied' ? (
                    <Check className="h-4 w-4 animate-pop text-mint-300" />
                  ) : copyState === 'failed' ? (
                    <X className="h-4 w-4 text-coral-300" />
                  ) : (
                    <Share2 className="h-4 w-4" />
                  )}
                  {copyState === 'copied'
                    ? 'Copied'
                    : copyState === 'failed'
                      ? 'Copy failed'
                      : 'Share'}
                </Button>
                <span role="status" aria-live="polite" className="sr-only">
                  {copyState === 'copied'
                    ? 'Link copied to clipboard'
                    : copyState === 'failed'
                      ? 'Could not copy link'
                      : ''}
                </span>
              </div>

              {contextLabel && !dataOnly && (
                <div
                  className="mt-3 flex animate-fade-up flex-wrap items-center gap-x-3 gap-y-1.5 text-xs text-mist-400"
                  style={{ animationDelay: '220ms' }}
                >
                  <span className="inline-flex items-center gap-1.5">
                    <span
                      className={cx(
                        'h-1.5 w-1.5 rounded-full',
                        continueEpisode ? 'bg-iris-300' : 'bg-mint-400',
                      )}
                    />
                    {contextLabel}
                  </span>
                  {continueEpisode && continuePct !== null && (
                    <span
                      aria-hidden
                      className="h-1 w-28 overflow-hidden rounded-full bg-white/10"
                    >
                      <span
                        className="block h-full rounded-full bg-gradient-to-r from-iris-400 to-mint-400 transition-[width] duration-500 ease-settle"
                        style={{ width: `${continuePct}%` }}
                      />
                    </span>
                  )}
                </div>
              )}

              <div
                className="mt-5 flex animate-fade-up flex-wrap items-center gap-2"
                style={{ animationDelay: '240ms' }}
              >
                <span className="text-[11px] font-semibold uppercase tracking-[0.14em] text-mist-500">
                  Watch on
                </span>
                {tabs.length > 0 ? (
                  <div
                    className="flex flex-wrap items-center gap-1 rounded-full bg-white/[0.03] p-1 ring-1 ring-white/5"
                    role="group"
                    aria-label="Sources"
                  >
                    {tabs.map((name) => {
                      const meta = providerMeta(name)
                      const active = name === provider
                      return (
                        <button
                          key={name}
                          type="button"
                          aria-pressed={active}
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

      <div className="mx-auto w-full max-w-[1440px] px-4 py-8 md:px-8">
        <section
          id="episodes"
          className="animate-fade-up relative scroll-mt-36 overflow-hidden rounded-3xl bg-white/[0.03] p-4 shadow-2xl shadow-black/20 ring-1 ring-white/5 sm:p-6"
        >
          <div
            aria-hidden
            className="pointer-events-none absolute -top-28 right-[-4rem] h-72 w-72 rounded-full bg-iris-500/[0.07] blur-[90px]"
          />
          <div
            aria-hidden
            className="pointer-events-none absolute inset-x-6 top-0 h-px bg-gradient-to-r from-transparent via-white/15 to-transparent"
          />

          <div className="relative">
            <div className="flex flex-wrap items-center justify-between gap-3">
              <div className="flex min-w-0 flex-wrap items-center gap-2.5">
                <span className="flex h-9 w-9 shrink-0 items-center justify-center rounded-xl bg-white/[0.06] ring-1 ring-white/10">
                  <Layers className="h-4 w-4 text-mist-200" />
                </span>
                <div className="min-w-0">
                  <h2 className="font-display text-lg font-bold uppercase tracking-[0.12em] text-white">
                    Episodes
                  </h2>
                  <p className="mt-0.5 text-[11px] text-mist-500">
                    {loading
                      ? 'Loading…'
                      : `${episodes.length} ${episodes.length === 1 ? 'episode' : 'episodes'}`}
                  </p>
                </div>
                <span
                  className={cx(
                    'inline-flex items-center gap-1.5 rounded-full px-2.5 py-1 text-[11px] font-semibold ring-1',
                    providerMeta(provider).chip,
                  )}
                >
                  <span className={cx('h-1.5 w-1.5 rounded-full', providerMeta(provider).dot)} />
                  {providerMeta(provider).label}
                </span>
              </div>

              <div className="flex flex-wrap items-center gap-2">
                <div className="relative">
                  <Search className="pointer-events-none absolute left-3 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-mist-500" />
                  <input
                    value={filterText}
                    onChange={(e) => setFilterText(e.target.value)}
                    placeholder="Find episode"
                    aria-label="Filter episodes"
                    className={cx(
                      'h-9 w-36 rounded-full bg-white/[0.06] pl-8 text-xs text-mist-100 outline-none ring-1 ring-white/10 transition duration-200 ease-settle placeholder:text-mist-500 focus:ring-iris-400/60 sm:w-48',
                      filterText ? 'pr-7' : 'pr-3',
                    )}
                  />
                  {filterText && (
                    <button
                      type="button"
                      onClick={clearFilter}
                      aria-label="Clear filter"
                      className="absolute right-2.5 top-1/2 -translate-y-1/2 text-mist-500 transition duration-200 ease-settle hover:text-white"
                    >
                      <X className="h-3.5 w-3.5" />
                    </button>
                  )}
                </div>
                <button
                  type="button"
                  onClick={toggleSort}
                  aria-label={
                    desc
                      ? 'Sorted newest first — switch to oldest first'
                      : 'Sorted oldest first — switch to newest first'
                  }
                  title="Toggle sort order"
                  className="inline-flex h-9 items-center gap-1.5 rounded-full bg-white/[0.06] px-3.5 text-xs font-medium text-mist-300 ring-1 ring-white/10 transition duration-200 ease-settle active:scale-[0.97] active:duration-100 hover:bg-white/10 hover:text-white"
                >
                  <ArrowUpDown className="h-3.5 w-3.5" />
                  {desc ? 'Newest first' : 'Oldest first'}
                </button>
                <div
                  className="flex items-center gap-1 rounded-full bg-white/[0.03] p-1 ring-1 ring-white/5"
                  role="group"
                  aria-label="Episode layout"
                >
                  <button
                    type="button"
                    onClick={() => changeView('grid')}
                    aria-pressed={view === 'grid'}
                    aria-label="Grid view"
                    className={cx(
                      'flex h-8 w-8 items-center justify-center rounded-full transition duration-200 ease-settle active:scale-[0.97] active:duration-100',
                      view === 'grid' ? 'bg-white text-ink-950' : 'text-mist-400 hover:text-white',
                    )}
                  >
                    <LayoutGrid className="h-4 w-4" />
                  </button>
                  <button
                    type="button"
                    onClick={() => changeView('list')}
                    aria-pressed={view === 'list'}
                    aria-label="List view"
                    className={cx(
                      'flex h-8 w-8 items-center justify-center rounded-full transition duration-200 ease-settle active:scale-[0.97] active:duration-100',
                      view === 'list' ? 'bg-white text-ink-950' : 'text-mist-400 hover:text-white',
                    )}
                  >
                    <List className="h-4 w-4" />
                  </button>
                </div>
              </div>
            </div>

            {!loading && !error && episodes.length > 0 && (
              <div className="mt-3 flex items-center gap-3">
                <div
                  aria-hidden
                  className="h-1.5 flex-1 overflow-hidden rounded-full bg-white/10"
                >
                  <div
                    className="h-full rounded-full bg-gradient-to-r from-iris-400 via-iris-300 to-mint-400 transition-[width] duration-500 ease-settle"
                    style={{ width: `${watchedPct}%` }}
                  />
                </div>
                <span className="shrink-0 text-[11px] font-semibold tabular-nums text-mist-400">
                  {watchedCount}/{episodes.length} watched
                  {inProgressCount > 0 ? ` · ${inProgressCount} in progress` : ''}
                </span>
              </div>
            )}

            <div className="mt-3 flex flex-wrap items-center justify-between gap-3 border-t border-white/5 pt-3">
              <div
                role="group"
                aria-label="Filter episodes by status"
                className="no-scrollbar flex max-w-full items-center gap-1 overflow-x-auto rounded-full bg-white/[0.03] p-1 ring-1 ring-white/5"
              >
                {statusFilters.map(({ key, label, count }) => {
                  const active = statusFilter === key
                  return (
                    <button
                      key={key}
                      type="button"
                      onClick={() => changeStatus(key)}
                      aria-pressed={active}
                      className={cx(
                        'inline-flex shrink-0 items-center rounded-full px-3 py-1 text-xs font-medium transition duration-200 ease-settle',
                        active ? 'bg-white text-ink-950' : 'text-mist-300 hover:text-white',
                      )}
                    >
                      {label}
                      <span
                        className={cx(
                          'ml-1 tabular-nums',
                          active ? 'text-ink-950/60' : 'text-mist-500',
                        )}
                      >
                        {count}
                      </span>
                    </button>
                  )
                })}
              </div>
            </div>

            {ranges.length > 1 && (
              <div className="mt-3 flex flex-wrap items-center gap-2">
                <span className="shrink-0 text-[10px] font-bold uppercase tracking-[0.16em] text-mist-500">
                  Range
                </span>
                <div
                  role="group"
                  aria-label="Episode ranges"
                  className="no-scrollbar flex min-w-0 max-w-full items-center gap-1 overflow-x-auto rounded-full bg-white/[0.03] p-1 ring-1 ring-white/5"
                >
                  <button
                    type="button"
                    onClick={() => changeRange(null)}
                    aria-pressed={validRange === null}
                    className={cx(
                      'shrink-0 rounded-full px-3 py-1 text-xs font-medium transition duration-200 ease-settle',
                      validRange === null
                        ? 'bg-white text-ink-950'
                        : 'text-mist-300 hover:text-white',
                    )}
                  >
                    All
                  </button>
                  {ranges.map(({ start, end }) => (
                    <button
                      key={start}
                      type="button"
                      onClick={() => changeRange(start)}
                      aria-pressed={validRange === start}
                      className={cx(
                        'shrink-0 rounded-full px-3 py-1 text-xs font-medium tabular-nums transition duration-200 ease-settle',
                        validRange === start
                          ? 'bg-white text-ink-950'
                          : 'text-mist-300 hover:text-white',
                      )}
                    >
                      {start}–{end}
                    </button>
                  ))}
                </div>
              </div>
            )}

            <div className="mt-5">
              {error ? (
                <ErrorNote
                  message={error}
                  onRetry={isRetryableError(error) ? () => setNonce((n) => n + 1) : undefined}
                />
              ) : loading ? (
                <>
                  <span role="status" className="sr-only">
                    Loading episodes…
                  </span>
                  <EpisodeSkeletons view={view} />
                </>
              ) : visible.length === 0 ? (
                <div className="flex flex-col items-center gap-3 rounded-2xl bg-white/[0.02] px-4 py-10 text-center ring-1 ring-white/5">
                  <span className="flex h-11 w-11 items-center justify-center rounded-2xl bg-white/[0.05] text-mist-400 ring-1 ring-white/10">
                    <SearchX className="h-5 w-5" />
                  </span>
                  <div>
                    <p className="text-sm font-medium text-mist-200">
                      {episodes.length === 0
                        ? 'No episodes available on this source.'
                        : 'No episodes match these filters.'}
                    </p>
                    <p className="mt-1 text-xs text-mist-500">
                      {episodes.length === 0
                        ? 'Try another source tab or retry the request.'
                        : 'Clear the filters or pick another range to see more.'}
                    </p>
                  </div>
                  <div className="flex flex-wrap items-center justify-center gap-2">
                    {episodes.length === 0 ? (
                      <Button size="sm" variant="outline" onClick={() => setNonce((n) => n + 1)}>
                        <RotateCw className="h-3.5 w-3.5" />
                        Retry
                      </Button>
                    ) : (
                      <Button size="sm" variant="secondary" onClick={clearAllFilters}>
                        Clear filters
                      </Button>
                    )}
                  </div>
                </div>
              ) : view === 'grid' ? (
                <div className="grid grid-cols-1 gap-3 sm:grid-cols-2 lg:grid-cols-3 xl:grid-cols-4">
                  {paged.map((ep, i) => (
                    <EpisodeTile
                      key={ep.id}
                      ep={ep}
                      progress={progressByEp.get(ep.id)}
                      isNextUp={nextUp?.id === ep.id}
                      delay={Math.min(i, 12) * 28}
                      playDisabled={playDisabled}
                      onPlay={() => playEpisode(ep)}
                      onToggleWatched={() => toggleWatched(ep)}
                    />
                  ))}
                </div>
              ) : (
                <div className="flex flex-col overflow-hidden rounded-xl ring-1 ring-white/5">
                  {paged.map((ep, i) => (
                    <EpisodeRow
                      key={ep.id}
                      ep={ep}
                      progress={progressByEp.get(ep.id)}
                      isNextUp={nextUp?.id === ep.id}
                      delay={Math.min(i, 16) * 20}
                      bordered={i > 0}
                      playDisabled={playDisabled}
                      onPlay={() => playEpisode(ep)}
                      onToggleWatched={() => toggleWatched(ep)}
                    />
                  ))}
                </div>
              )}

              {!error && !loading && visible.length > 0 && (
                <div className="mt-5 border-t border-white/5 pt-4">
                  <div className="flex flex-wrap items-center justify-between gap-3">
                    <div className="flex flex-wrap items-center gap-3">
                      <p className="text-xs text-mist-500">
                        Showing {(safePage - 1) * PAGE_SIZE + 1}–
                        {Math.min(safePage * PAGE_SIZE, visible.length)} of {visible.length} episodes
                      </p>
                      <form onSubmit={jumpToEpisode} noValidate className="flex items-center gap-1.5">
                        <input
                          type="number"
                          inputMode="numeric"
                          min={1}
                          value={jumpValue}
                          onChange={(e) => {
                            setJumpValue(e.target.value)
                            if (jumpError) setJumpError(null)
                          }}
                          placeholder="Ep #"
                          aria-label="Jump to episode"
                          aria-invalid={jumpError ? true : undefined}
                          aria-describedby={jumpError ? 'jump-error' : undefined}
                          className={cx(
                            'h-8 w-16 rounded-full bg-white/[0.06] px-3 text-xs text-mist-100 outline-none ring-1 transition duration-200 ease-settle placeholder:text-mist-500 focus:ring-iris-400/60',
                            jumpError ? 'ring-coral-400/70' : 'ring-white/10',
                          )}
                        />
                        <button
                          type="submit"
                          className="inline-flex h-8 items-center gap-1.5 rounded-full bg-white/[0.06] px-3 text-xs font-medium text-mist-200 ring-1 ring-white/10 transition duration-200 ease-settle active:scale-[0.97] active:duration-100 hover:bg-white/10 hover:text-white"
                        >
                          Go
                        </button>
                      </form>
                    </div>
                    {pageCount > 1 && (
                      <div className="flex flex-wrap items-center gap-1.5 rounded-full bg-white/[0.03] p-1 ring-1 ring-white/5">
                        <button
                          type="button"
                          disabled={safePage <= 1}
                          onClick={() => changePage(safePage - 1)}
                          aria-label="Previous page"
                          className="inline-flex h-8 items-center gap-1 rounded-full px-3 text-xs font-medium text-mist-200 transition duration-200 ease-settle active:scale-[0.97] active:duration-100 hover:bg-white/10 hover:text-white disabled:opacity-35 disabled:hover:bg-transparent"
                        >
                          <ChevronLeft className="h-3.5 w-3.5" />
                          <span className="hidden sm:inline">Previous</span>
                        </button>
                        {pageWindow(safePage, pageCount).map((p, i) =>
                          p === 'gap' ? (
                            <span key={`gap-${i}`} className="px-1 text-xs text-mist-500">
                              …
                            </span>
                          ) : (
                            <button
                              key={p}
                              type="button"
                              onClick={() => changePage(p)}
                              aria-label={`Page ${p}`}
                              aria-current={p === safePage ? 'page' : undefined}
                              className={cx(
                                'h-8 min-w-8 rounded-full px-2 text-xs font-medium tabular-nums transition duration-200 ease-settle active:scale-[0.97] active:duration-100',
                                p === safePage
                                  ? 'bg-white text-ink-950 shadow-sm shadow-white/20'
                                  : 'text-mist-300 hover:bg-white/10 hover:text-white',
                              )}
                            >
                              {p}
                            </button>
                          ),
                        )}
                        <button
                          type="button"
                          disabled={safePage >= pageCount}
                          onClick={() => changePage(safePage + 1)}
                          aria-label="Next page"
                          className="inline-flex h-8 items-center gap-1 rounded-full px-3 text-xs font-medium text-mist-200 transition duration-200 ease-settle active:scale-[0.97] active:duration-100 hover:bg-white/10 hover:text-white disabled:opacity-35 disabled:hover:bg-transparent"
                        >
                          <span className="hidden sm:inline">Next</span>
                          <ChevronRight className="h-3.5 w-3.5" />
                        </button>
                      </div>
                    )}
                  </div>
                  {jumpError && (
                    <p id="jump-error" role="alert" className="mt-2 text-xs text-coral-300">
                      {jumpError}
                    </p>
                  )}
                </div>
              )}
            </div>
          </div>
        </section>

        <RelatedTitles item={item} genres={genres} />

        <p className="mt-6 text-xs text-mist-500">
          Not the right title?{' '}
          <Link to="/search" className="text-iris-300 underline underline-offset-4 hover:text-white">
            Search for another
          </Link>
          .
        </p>
      </div>
    </>
  )
}
