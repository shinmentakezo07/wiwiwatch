import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { Link, useLocation, useNavigate, useParams } from 'react-router-dom'
import {
  AlertTriangle,
  ArrowLeft,
  ArrowUpRight,
  Bookmark,
  BookmarkCheck,
  Check,
  ChevronDown,
  ChevronUp,
  Info,
  ListVideo,
  Play,
  RotateCw,
  Server as ServerIcon,
  SkipBack,
  SkipForward,
} from 'lucide-react'
import { Poster } from '../components/AnimeCard'
import { Player } from '../components/Player'
import { Button, ErrorNote, Spinner } from '../components/ui'
import { api } from '../lib/api'
import { hydrateItem, usableItem } from '../lib/hydrate'
import {
  getProgress,
  inWatchlist,
  loadAnimeMeta,
  loadAutoplayNext,
  loadHistory,
  loadProgressMap,
  loadWatchSnapshot,
  saveAnimeMeta,
  saveAutoplayNext,
  saveProgress,
  saveWatchSnapshot,
  toggleWatchlist,
  upsertHistory,
  userReady,
} from '../lib/storage'
import type { Episode, Server, UnifiedResult } from '../lib/types'
import {
  cx,
  formatStatus,
  isDataProvider,
  isKnownProvider,
  isRetryableError,
  providerMeta,
} from '../lib/utils'
import { isRecord, toEpisode, toUnifiedResult } from '../lib/validate'
import { NotFound } from './NotFound'

interface WatchState {
  item?: UnifiedResult
  episode?: Episode
  episodes?: Episode[]
}

const SERVER_TYPE_LABEL: Record<string, string> = { sub: 'Sub', dub: 'Dub', hsub: 'H-Sub' }

function formatTime(total: number): string {
  const s = Math.max(0, Math.floor(total))
  const h = Math.floor(s / 3600)
  const m = Math.floor((s % 3600) / 60)
  const sec = s % 60
  return h > 0
    ? `${h}:${String(m).padStart(2, '0')}:${String(sec).padStart(2, '0')}`
    : `${m}:${String(sec).padStart(2, '0')}`
}

function Equalizer() {
  return (
    <span className="flex h-4 w-4 shrink-0 items-end justify-center gap-[2px]" aria-hidden>
      {[0, 1, 2].map((i) => (
        <span
          key={i}
          className="h-full w-[3px] origin-bottom animate-eq rounded-full bg-iris-300"
          style={{ animationDelay: `${i * 140}ms` }}
        />
      ))}
    </span>
  )
}

function EpisodeThumb({
  ep,
  active,
  pct,
}: {
  ep: Episode
  active: boolean
  pct?: number
}) {
  const [failedSrc, setFailedSrc] = useState<string | null>(null)
  const show = Boolean(ep.image) && failedSrc !== ep.image
  return (
    <span
      className={cx(
        'relative block h-12 w-20 shrink-0 overflow-hidden rounded-lg bg-ink-900 ring-1 transition duration-200 ease-settle',
        active ? 'ring-iris-400/50' : 'ring-white/10 group-hover:ring-white/25',
      )}
    >
      {show ? (
        <img
          src={ep.image}
          alt=""
          aria-hidden
          loading="lazy"
          onError={() => setFailedSrc(ep.image ?? null)}
          className="h-full w-full object-cover"
        />
      ) : (
        <span className="flex h-full w-full items-center justify-center bg-gradient-to-br from-white/[0.07] via-transparent to-transparent font-display text-base font-extrabold text-mist-400">
          {ep.number || '–'}
        </span>
      )}
      {active && <span aria-hidden className="absolute inset-0 bg-iris-500/15" />}
      {pct !== undefined && pct > 0 && (
        <span aria-hidden className="absolute inset-x-0 bottom-0 h-0.5 bg-ink-950/70">
          <span
            className="block h-full bg-iris-300 transition-[width] duration-500 ease-settle"
            style={{ width: `${pct}%` }}
          />
        </span>
      )}
    </span>
  )
}

export function Watch() {
  const { provider = '', animeId = '', episodeId = '' } = useParams()
  const location = useLocation()
  const navigate = useNavigate()
  const rawState = location.state as unknown
  const routeState = useMemo<WatchState | null>(() => {
    if (!isRecord(rawState)) return null
    const out: WatchState = {}
    const routeItem = toUnifiedResult(rawState.item)
    if (!routeItem) return null
    const entry = routeItem.providers[provider]
    if (!entry || entry.id !== animeId) return null
    out.item = routeItem
    const routeEpisode = toEpisode(rawState.episode)
    if (routeEpisode) out.episode = routeEpisode
    if (Array.isArray(rawState.episodes)) {
      const eps = rawState.episodes
        .map(toEpisode)
        .filter((ep): ep is Episode => ep !== null)
      if (eps.length > 0) out.episodes = eps
    }
    return out
  }, [rawState, provider, animeId])
  const snapshotKey = `${provider}:${animeId}:${episodeId}`
  const episodesKey = `${provider}:${animeId}`
  const hydrateKey = episodesKey
  const detailLink = `/anime/${encodeURIComponent(provider)}/${encodeURIComponent(animeId)}`
  const validProvider = isKnownProvider(provider)

  const snapshot = useMemo(() => loadWatchSnapshot(snapshotKey), [snapshotKey])
  const routeItem = routeState?.item
  const [hydratedState, setHydratedState] = useState<{ key: string; item: UnifiedResult } | null>(
    null,
  )
  const hydrated = hydratedState?.key === hydrateKey ? hydratedState.item : undefined
  const [hydrateSettledKey, setHydrateSettledKey] = useState('')
  const item = useMemo<UnifiedResult | undefined>(() => {
    const candidates = [routeItem, loadAnimeMeta(provider, animeId), snapshot?.item, hydrated]
    return (
      candidates.find((candidate) => usableItem(candidate, animeId)) ??
      candidates.find((candidate): candidate is UnifiedResult => candidate != null) ??
      undefined
    )
  }, [routeItem, provider, animeId, snapshot, hydrated])
  const hydrationPending = !usableItem(item, animeId) && hydrateSettledKey !== hydrateKey
  const slug = item?.providers[provider]?.slug
  const knownTitle = item?.title && item.title !== animeId ? item.title : ''

  // Direct URL visits (pasted links) carry no router state or saved meta, so
  // hydrate the title from history or a search-by-id lookup.
  useEffect(() => {
    if (!validProvider) return
    if (usableItem(item, animeId)) {
      setHydrateSettledKey(hydrateKey)
      return
    }
    const ctrl = new AbortController()
    hydrateItem(provider, animeId, ctrl.signal)
      .then((hit) => {
        if (ctrl.signal.aborted) return
        if (hit) {
          setHydratedState({ key: hydrateKey, item: hit })
          saveAnimeMeta(provider, animeId, hit)
        }
      })
      .catch(() => {
        // No metadata — the page still renders the episode list.
      })
      .finally(() => {
        if (!ctrl.signal.aborted) setHydrateSettledKey(hydrateKey)
      })
    return () => ctrl.abort()
  }, [validProvider, item, provider, animeId, hydrateKey])

  // Metadata providers (anilist/jikan) can't play: bounce to the detail page,
  // which jumps to the first streaming source carrying the title.
  const dataOnly = isDataProvider(provider)
  useEffect(() => {
    if (!dataOnly) return
    navigate(detailLink, { replace: true, state: item ? { item } : undefined })
  }, [dataOnly, detailLink, navigate, item])

  /* ---------------- episodes ---------------- */
  const initialEpisodes = routeState?.episodes ?? snapshot?.episodes
  const [episodes, setEpisodes] = useState<Episode[]>(() => initialEpisodes ?? [])
  const [episodesFor, setEpisodesFor] = useState<string>(() =>
    initialEpisodes?.length ? episodesKey : '',
  )
  const [episodesLoading, setEpisodesLoading] = useState(
    () => !(initialEpisodes && initialEpisodes.length > 0),
  )
  const [episodesError, setEpisodesError] = useState<string | null>(null)
  const [episodesNonce, setEpisodesNonce] = useState(0)

  useEffect(() => {
    if (!validProvider || episodesFor === episodesKey || dataOnly) return
    const fromState = routeState?.episodes ?? snapshot?.episodes
    if (fromState && fromState.length > 0) {
      setEpisodes(fromState)
      setEpisodesFor(episodesKey)
      return
    }
    const ctrl = new AbortController()
    setEpisodesLoading(true)
    setEpisodesError(null)
    api
      .episodes(provider, animeId, { slug, title: knownTitle || undefined }, ctrl.signal)
      .then((res) => {
        if (ctrl.signal.aborted) return
        setEpisodes(res.episodes)
        setEpisodesFor(episodesKey)
      })
      .catch((e: Error) => {
        if (!ctrl.signal.aborted) setEpisodesError(e.message)
      })
      .finally(() => {
        if (!ctrl.signal.aborted) setEpisodesLoading(false)
      })
    return () => ctrl.abort()
  }, [
    validProvider,
    episodesKey,
    episodesFor,
    provider,
    animeId,
    slug,
    knownTitle,
    dataOnly,
    routeState,
    snapshot,
    episodesNonce,
  ])

  const episode = useMemo<Episode>(() => {
    if (episodesFor === episodesKey) {
      const found = episodes.find((e) => e.id === episodeId)
      if (found) return found
    }
    if (routeState?.episode?.id === episodeId) return routeState.episode
    if (snapshot?.episode?.id === episodeId) return snapshot.episode
    return { id: episodeId, number: 0, title: episodeId }
  }, [episodes, episodesFor, episodesKey, episodeId, routeState, snapshot])

  const orderedEpisodes = useMemo(
    () =>
      episodesFor === episodesKey ? [...episodes].sort((a, b) => a.number - b.number) : [],
    [episodes, episodesFor, episodesKey],
  )

  const currentIndex = orderedEpisodes.findIndex((e) => e.id === episodeId)
  const prevEp = currentIndex > 0 ? orderedEpisodes[currentIndex - 1] : undefined
  const nextEp =
    currentIndex >= 0 && currentIndex < orderedEpisodes.length - 1
      ? orderedEpisodes[currentIndex + 1]
      : undefined

  /* ---------------- servers ---------------- */
  const [servers, setServers] = useState<Server[]>([])
  const [serversFor, setServersFor] = useState('')
  const [serversLoading, setServersLoading] = useState(true)
  const [serversError, setServersError] = useState<string | null>(null)
  const [serversNonce, setServersNonce] = useState(0)
  const [activeIdx, setActiveIdx] = useState(0)
  const [attempt, setAttempt] = useState(0)
  const [failure, setFailure] = useState<string | null>(null)
  const [fallbackNote, setFallbackNote] = useState<string | null>(null)
  const [isPlaying, setIsPlaying] = useState(false)
  const triedRef = useRef<Set<number>>(new Set())
  const triesRef = useRef(0)

  useEffect(() => {
    if (dataOnly || !validProvider) return
    const ctrl = new AbortController()
    setServers([])
    setServersFor('')
    setServersLoading(true)
    setServersError(null)
    setFailure(null)
    setFallbackNote(null)
    setIsPlaying(false)
    setActiveIdx(0)
    triedRef.current = new Set([0])
    triesRef.current = 0
    api
      .servers(provider, episodeId, ctrl.signal)
      .then((res) => {
        if (ctrl.signal.aborted) return
        setServers(res.servers)
        setServersFor(episodeId)
        const firstSub = res.servers.findIndex((s) => s.type === 'sub')
        const initial = firstSub >= 0 ? firstSub : 0
        setActiveIdx(initial)
        triedRef.current = new Set([initial])
        if (res.servers.length === 0) setServersError('No servers found for this episode.')
      })
      .catch((e: Error) => {
        if (!ctrl.signal.aborted) setServersError(e.message)
      })
      .finally(() => {
        if (!ctrl.signal.aborted) setServersLoading(false)
      })
    return () => ctrl.abort()
  }, [validProvider, provider, episodeId, serversNonce])

  const serverReady =
    serversFor === episodeId && servers.length > 0 && Boolean(servers[activeIdx])

  const serverGroups = useMemo(() => {
    const map = new Map<string, { server: Server; idx: number }[]>()
    servers.forEach((server, idx) => {
      const key = server.type || 'other'
      const list = map.get(key) ?? []
      list.push({ server, idx })
      map.set(key, list)
    })
    const rank: Record<string, number> = { sub: 0, hsub: 0, dub: 1 }
    return Array.from(map.entries()).sort((a, b) => (rank[a[0]] ?? 2) - (rank[b[0]] ?? 2))
  }, [servers])

  const handleFail = useCallback(
    (reason: string) => {
      const nextIdx = servers.findIndex((_, i) => !triedRef.current.has(i))
      if (nextIdx === -1 || triesRef.current >= 3) {
        setFallbackNote(null)
        setIsPlaying(false)
        setFailure(reason)
        return
      }
      triesRef.current += 1
      triedRef.current.add(nextIdx)
      setIsPlaying(false)
      setFallbackNote(
        `${servers[activeIdx]?.name ?? 'This server'} failed — trying ${servers[nextIdx].name}…`,
      )
      setActiveIdx(nextIdx)
    },
    [servers, activeIdx],
  )

  const selectServer = (idx: number) => {
    triedRef.current = new Set([idx])
    triesRef.current = 0
    setFailure(null)
    setFallbackNote(null)
    setIsPlaying(false)
    setActiveIdx(idx)
    setAttempt((a) => a + 1)
  }

  /* ---------------- resume + progress ---------------- */
  const [progressState, setProgressState] = useState(() => {
    const p = getProgress(provider, episodeId)
    return { key: snapshotKey, time: p?.time ?? 0, duration: p?.duration ?? 0 }
  })
  const [userTick, setUserTick] = useState(0)
  const storedProgress = useMemo(
    () => getProgress(provider, episodeId),
    // userTick re-reads server-side progress once hydration lands.
    [provider, episodeId, userTick],
  )
  const liveProgress =
    progressState.key === snapshotKey
      ? progressState
      : {
          key: snapshotKey,
          time: storedProgress?.time ?? 0,
          duration: storedProgress?.duration ?? 0,
        }
  const resumeAt = liveProgress.time
  const livePct =
    liveProgress.duration > 0
      ? Math.min(100, Math.round((liveProgress.time / liveProgress.duration) * 100))
      : 0

  // Progress/autoplay live server-side; re-read when the first fetch settles
  // so a hard load still resumes and honors the saved toggle.
  useEffect(() => {
    userReady().then(() => {
      setUserTick((t) => t + 1)
      setAutoplayNext(loadAutoplayNext())
      setProgressState((r) => {
        if (r.key === snapshotKey && r.time === 0) {
          const p = getProgress(provider, episodeId)
          return { key: snapshotKey, time: p?.time ?? 0, duration: p?.duration ?? 0 }
        }
        return r
      })
    })
  }, [snapshotKey, provider, episodeId])

  const itemRef = useRef(item)
  itemRef.current = item
  const episodeRef = useRef(episode)
  episodeRef.current = episode

  const onProgress = useCallback(
    (time: number, duration: number) => {
      saveProgress(provider, episodeId, time, duration)
      setProgressState({ key: snapshotKey, time, duration })
      const it = itemRef.current
      const ep = episodeRef.current
      const existing = loadHistory().find(
        (entry) => entry.provider === provider && entry.animeId === animeId,
      )
      const showTitle = it?.title && it.title !== animeId ? it.title : existing?.title
      // Never poison history with a raw id or the episode title; wait until
      // the show title and episode number are known.
      if (!showTitle || ep.number <= 0) return
      upsertHistory({
        provider,
        animeId,
        title: showTitle,
        image: it?.image ?? existing?.image,
        episodeId,
        episodeNumber: ep.number,
        episodeTitle: ep.title && ep.title !== ep.id ? ep.title : undefined,
        progress: time,
        duration,
        updatedAt: Date.now(),
      })
    },
    [provider, animeId, episodeId, snapshotKey],
  )

  /* ---------------- navigation ---------------- */
  const [autoplayNext, setAutoplayNext] = useState(loadAutoplayNext)
  const toggleAutoplay = () => {
    const next = !autoplayNext
    setAutoplayNext(next)
    saveAutoplayNext(next)
  }

  const [watchlistTick, setWatchlistTick] = useState(0)
  const inList = useMemo(
    () => inWatchlist(provider, animeId),
    [provider, animeId, userTick, watchlistTick],
  )
  const toggleList = () => {
    if (!knownTitle) return
    toggleWatchlist({ provider, animeId, title: knownTitle, image: item?.image })
    setWatchlistTick((t) => t + 1)
  }

  const goToEpisode = (ep: Episode) => {
    navigate(
      `/watch/${encodeURIComponent(provider)}/${encodeURIComponent(animeId)}/${encodeURIComponent(ep.id)}`,
      { state: { item, episode: ep, episodes } satisfies WatchState },
    )
  }

  const handleEnded = () => {
    if (autoplayNext && nextEp) goToEpisode(nextEp)
  }

  // Persist enough state to survive a refresh on this watch page. The episode
  // list is refetched on refresh instead of copied into every episode snapshot.
  useEffect(() => {
    saveWatchSnapshot(snapshotKey, { item, episode })
  }, [snapshotKey, item, episode])

  const progressByEp = useMemo(() => {
    const map = new Map<string, { pct: number; completed: boolean }>()
    if (episodesFor !== episodesKey) return map
    const progress = loadProgressMap(provider)
    for (const ep of episodes) {
      const stored = progress.get(ep.id)
      const p =
        ep.id === episodeId && liveProgress.time > 5
          ? { time: liveProgress.time, duration: liveProgress.duration }
          : stored
      if (!p || p.time <= 5) continue
      if (p.duration > 0) {
        const pct = Math.min(100, Math.round((p.time / p.duration) * 100))
        map.set(ep.id, { pct, completed: pct >= 95 })
      } else {
        map.set(ep.id, { pct: 0, completed: false })
      }
    }
    return map
  }, [
    episodes,
    episodesFor,
    episodesKey,
    provider,
    episodeId,
    liveProgress.time,
    liveProgress.duration,
    userTick,
  ])

  // Only render a window of the episode list around the current episode;
  // long-running shows have 1000+ episodes and don't belong in the DOM at once.
  const WINDOW = 60
  // Window offset is pinned to the episode it was chosen for, so navigating
  // to another episode re-centers the list around it.
  const [win, setWin] = useState<{ ep: string; start: number } | null>(null)
  const totalEpisodes = orderedEpisodes.length
  const maxStart = Math.max(0, totalEpisodes - WINDOW)
  const centeredStart =
    currentIndex < 0 ? 0 : Math.max(0, Math.min(currentIndex - Math.floor(WINDOW / 2), maxStart))
  const winStart = Math.max(
    0,
    Math.min(win && win.ep === episodeId ? win.start : centeredStart, maxStart),
  )
  const winEpisodes = orderedEpisodes.slice(winStart, winStart + WINDOW)
  const listRef = useRef<HTMLDivElement>(null)
  const activeEpRef = useRef<HTMLButtonElement>(null)

  useEffect(() => {
    const c = listRef.current
    const a = activeEpRef.current
    if (!c || !a) return
    c.scrollTop = a.offsetTop - c.clientHeight / 2 + a.clientHeight / 2
  }, [episodeId, winStart, totalEpisodes])

  const completedCount = useMemo(
    () =>
      orderedEpisodes.reduce((n, ep) => n + (progressByEp.get(ep.id)?.completed ? 1 : 0), 0),
    [orderedEpisodes, progressByEp],
  )
  const watchedPct = totalEpisodes > 0 ? Math.round((completedCount / totalEpisodes) * 100) : 0

  const [jumpValue, setJumpValue] = useState('')
  const [jumpMiss, setJumpMiss] = useState(false)

  useEffect(() => {
    setJumpValue('')
    setJumpMiss(false)
  }, [episodeId])

  const jumpToEpisode = (e: React.FormEvent) => {
    e.preventDefault()
    const num = parseInt(jumpValue, 10)
    if (!Number.isFinite(num)) return
    const target = orderedEpisodes.find((ep) => ep.number === num)
    if (!target) {
      setJumpMiss(true)
      return
    }
    setJumpValue('')
    setJumpMiss(false)
    goToEpisode(target)
  }

  const meta = providerMeta(provider)
  const backdrop = episode.image ?? item?.image
  const ambient = item?.image ?? episode.image
  const metaChips = [
    item?.format,
    item?.year ? String(item.year) : '',
    formatStatus(item?.status),
  ].filter((chip): chip is string => Boolean(chip))
  const otherServerIdx = servers.findIndex((_, i) => i !== activeIdx)

  if (!validProvider) return <NotFound />

  return (
    <div className="relative isolate">
      {ambient && (
        <div
          aria-hidden
          className="pointer-events-none absolute inset-x-0 top-0 -z-10 h-[720px] overflow-hidden"
        >
          <img
            src={ambient}
            alt=""
            className="animate-kenburns h-full w-full scale-110 object-cover opacity-[0.14] grayscale blur-3xl"
          />
          <div className="absolute inset-0 bg-[radial-gradient(ellipse_75%_55%_at_50%_-5%,rgba(56,189,248,0.10),transparent_60%)]" />
          <div className="absolute inset-0 bg-gradient-to-b from-ink-950/40 via-ink-950/70 to-ink-950" />
        </div>
      )}

      <div className="relative mx-auto w-full max-w-[1440px] px-4 pb-16 pt-5 md:px-8">
        <div className="mb-5 flex flex-wrap items-center gap-2.5">
          <Link
            to={detailLink}
            state={{ item }}
            className="group inline-flex items-center gap-1.5 rounded-full bg-white/[0.05] px-3 py-1.5 text-sm text-mist-200 ring-1 ring-white/10 backdrop-blur transition duration-200 ease-settle hover:bg-white/10 hover:text-white"
          >
            <ArrowLeft className="h-4 w-4 transition-transform duration-200 ease-settle group-hover:-translate-x-0.5" />
            Details
          </Link>
          <Link
            to={detailLink}
            state={{ item }}
            className="min-w-0 max-w-[52vw] truncate text-sm text-mist-300 transition duration-200 ease-settle hover:text-white sm:max-w-none"
          >
            {knownTitle || (hydrationPending ? 'Loading title…' : episode.title || 'Episode')}
          </Link>
          <span className="ml-auto hidden items-center gap-1.5 rounded-full bg-white/[0.04] px-3 py-1 text-[11px] font-medium text-mist-400 ring-1 ring-white/5 sm:inline-flex">
            <ListVideo className="h-3.5 w-3.5" />
            {orderedEpisodes.length > 0
              ? `Episode ${episode.number || '–'} of ${orderedEpisodes.length}`
              : episode.number
                ? `Episode ${episode.number}`
                : 'Now playing'}
          </span>
        </div>

        <div className="grid grid-cols-1 gap-6 lg:grid-cols-[minmax(0,1fr)_360px]">
          <div className="min-w-0">
            <div className="group/stage relative isolate">
              <div
                aria-hidden
                className="pointer-events-none absolute -inset-2 -z-10 rounded-[2rem] bg-gradient-to-br from-white/10 via-iris-500/[0.06] to-transparent blur-2xl"
              />
              <div className="relative aspect-video w-full overflow-hidden rounded-3xl bg-black shadow-[0_32px_90px_-24px_rgba(0,0,0,0.95)] ring-1 ring-white/10 transition duration-500 ease-settle group-hover/stage:ring-white/20">
                {failure ? (
                  <div className="relative flex h-full w-full animate-fade-in flex-col items-center justify-center gap-4 overflow-hidden px-6 text-center">
                    {backdrop && (
                      <img
                        src={backdrop}
                        alt=""
                        aria-hidden
                        className="absolute inset-0 h-full w-full scale-110 object-cover opacity-20 blur-2xl"
                      />
                    )}
                    <div
                      aria-hidden
                      className="absolute inset-0 bg-gradient-to-b from-ink-950/70 via-ink-950/85 to-ink-950"
                    />
                    <span className="relative flex h-14 w-14 items-center justify-center rounded-2xl bg-coral-500/15 text-coral-300 ring-1 ring-coral-500/30">
                      <AlertTriangle className="h-7 w-7" />
                    </span>
                    <div className="relative max-w-md">
                      <p className="font-display text-lg font-bold text-white">Playback failed</p>
                      <p className="mt-1 text-sm leading-relaxed text-mist-300">
                        Every server we tried couldn't start this episode — {failure}
                      </p>
                    </div>
                    <div className="relative flex flex-wrap items-center justify-center gap-2">
                      <Button variant="primary" size="sm" onClick={() => selectServer(activeIdx)}>
                        <RotateCw className="h-3.5 w-3.5" />
                        Retry this server
                      </Button>
                      {otherServerIdx >= 0 && (
                        <Button
                          variant="secondary"
                          size="sm"
                          onClick={() => selectServer(otherServerIdx)}
                        >
                          Try {servers[otherServerIdx].name}
                        </Button>
                      )}
                    </div>
                  </div>
                ) : serversLoading ? (
                  <div className="relative flex h-full w-full flex-col items-center justify-center gap-3 overflow-hidden">
                    {backdrop && (
                      <img
                        src={backdrop}
                        alt=""
                        aria-hidden
                        className="absolute inset-0 h-full w-full scale-110 object-cover opacity-20 blur-2xl"
                      />
                    )}
                    <div
                      aria-hidden
                      className="absolute inset-0 bg-gradient-to-b from-ink-950/70 via-ink-950/60 to-ink-950/90"
                    />
                    <div className="relative flex h-12 w-12 items-center justify-center">
                      <span
                        aria-hidden
                        className="absolute inset-0 animate-spin rounded-full border-2 border-transparent border-t-iris-300"
                      />
                      <ServerIcon className="h-5 w-5 text-mist-200" />
                    </div>
                    <div className="relative text-center">
                      <p className="text-sm font-medium text-mist-100">Loading servers…</p>
                      <p className="mt-1 text-[11px] text-mist-400">
                        Checking available sources for this episode
                      </p>
                    </div>
                  </div>
                ) : serversError ? (
                  <div className="relative flex h-full w-full items-center justify-center overflow-hidden p-6">
                    {backdrop && (
                      <img
                        src={backdrop}
                        alt=""
                        aria-hidden
                        className="absolute inset-0 h-full w-full scale-110 object-cover opacity-15 blur-2xl"
                      />
                    )}
                    <div aria-hidden className="absolute inset-0 bg-ink-950/75" />
                    <ErrorNote
                      className="relative max-w-md"
                      message={serversError}
                      onRetry={
                        isRetryableError(serversError)
                          ? () => setServersNonce((n) => n + 1)
                          : undefined
                      }
                    />
                  </div>
                ) : serverReady ? (
                  <Player
                    provider={provider}
                    server={servers[activeIdx]}
                    episodeKey={`${provider}:${episodeId}`}
                    serverKey={`${episodeId}:${activeIdx}:${attempt}`}
                    resumeAt={resumeAt}
                    poster={backdrop}
                    onProgress={onProgress}
                    onEnded={handleEnded}
                    onFail={handleFail}
                    onPlay={() => setFallbackNote(null)}
                    onPlayingChange={setIsPlaying}
                  />
                ) : (
                  <div className="flex h-full w-full items-center justify-center">
                    <Spinner className="h-7 w-7" />
                  </div>
                )}
              </div>
            </div>

            <div className="mt-5 animate-fade-up">
              <div className="flex flex-col gap-4 sm:flex-row sm:flex-wrap sm:items-start sm:justify-between">
                <div className="min-w-0 sm:flex-1">
                  <div className="flex flex-wrap items-center gap-2">
                    <span className="inline-flex items-center gap-1.5 whitespace-nowrap rounded-full bg-white/[0.07] px-2.5 py-1 text-[11px] font-bold uppercase tracking-[0.12em] text-mist-100 ring-1 ring-white/10">
                      EP {episode.number || '–'}
                    </span>
                    <span
                      className={cx(
                        'inline-flex items-center gap-1.5 whitespace-nowrap rounded-full px-2.5 py-1 text-[11px] font-semibold ring-1',
                        meta.chip,
                      )}
                    >
                      <span className={cx('h-1.5 w-1.5 rounded-full', meta.dot)} />
                      {meta.label}
                    </span>
                    {liveProgress.time > 5 && liveProgress.duration === 0 && (
                      <span className="inline-flex items-center gap-1.5 whitespace-nowrap rounded-full bg-iris-500/10 px-2.5 py-1 text-[11px] font-semibold text-iris-200 ring-1 ring-iris-400/20">
                        Resuming at {formatTime(liveProgress.time)}
                      </span>
                    )}
                    {liveProgress.duration > 0 && livePct >= 95 && (
                      <span className="inline-flex items-center gap-1 whitespace-nowrap rounded-full bg-mint-500/10 px-2.5 py-1 text-[11px] font-semibold text-mint-300 ring-1 ring-mint-400/20">
                        <Check className="h-3 w-3" />
                        Watched
                      </span>
                    )}
                  </div>

                  <h1 className="mt-2.5 font-display text-2xl font-bold leading-tight tracking-tight text-white sm:text-3xl">
                    {episode.title || (episode.number ? `Episode ${episode.number}` : 'Now playing')}
                  </h1>

                  <div className="mt-2 flex flex-wrap items-center gap-x-3 gap-y-1.5 text-sm text-mist-400">
                    <Link
                      to={detailLink}
                      state={{ item }}
                      className="group inline-flex max-w-full items-center gap-1 truncate font-medium text-mist-300 transition duration-200 ease-settle hover:text-white"
                    >
                      <span className="truncate">
                        {knownTitle || (hydrationPending ? 'Loading title…' : episode.title || 'Episode')}
                      </span>
                      <ArrowUpRight className="h-3.5 w-3.5 shrink-0 transition-transform duration-200 ease-settle group-hover:-translate-y-0.5 group-hover:translate-x-0.5" />
                    </Link>
                    {metaChips.length > 0 && (
                      <span className="inline-flex flex-wrap items-center gap-1.5">
                        {metaChips.map((chip) => (
                          <span
                            key={chip}
                            className="rounded-full bg-white/[0.05] px-2.5 py-0.5 text-[11px] font-medium text-mist-300 ring-1 ring-white/10"
                          >
                            {chip}
                          </span>
                        ))}
                      </span>
                    )}
                  </div>

                  {liveProgress.duration > 0 && liveProgress.time > 1 && (
                    <div className="mt-4 max-w-sm">
                      <div className="flex items-center justify-between gap-3 text-[11px] font-medium tabular-nums text-mist-400">
                        <span>
                          {formatTime(liveProgress.time)}
                          <span className="mx-1 text-mist-500">/</span>
                          {formatTime(liveProgress.duration)}
                        </span>
                        <span className={livePct >= 95 ? 'text-mint-300' : 'text-mist-300'}>
                          {livePct}%
                        </span>
                      </div>
                      <div className="mt-1.5 h-1.5 overflow-hidden rounded-full bg-white/10">
                        <div
                          className="h-full rounded-full bg-gradient-to-r from-iris-400 via-iris-300 to-mint-300 transition-[width] duration-500 ease-settle"
                          style={{ width: `${livePct}%` }}
                        />
                      </div>
                    </div>
                  )}
                </div>

                <div className="flex flex-wrap items-center gap-2">
                  <Button
                    variant="secondary"
                    size="sm"
                    className="flex-1 sm:flex-none"
                    disabled={!prevEp}
                    onClick={() => prevEp && goToEpisode(prevEp)}
                    aria-label={
                      prevEp
                        ? `Previous episode: ${prevEp.title || `Episode ${prevEp.number}`}`
                        : 'Previous episode'
                    }
                  >
                    <SkipBack className="h-3.5 w-3.5" />
                    Prev
                  </Button>
                  <Button
                    variant="secondary"
                    size="sm"
                    className="flex-1 sm:flex-none"
                    disabled={!nextEp}
                    onClick={() => nextEp && goToEpisode(nextEp)}
                    aria-label={
                      nextEp
                        ? `Next episode: ${nextEp.title || `Episode ${nextEp.number}`}`
                        : 'Next episode'
                    }
                  >
                    Next
                    <SkipForward className="h-3.5 w-3.5" />
                  </Button>
                  <button
                    type="button"
                    role="switch"
                    aria-checked={autoplayNext}
                    onClick={toggleAutoplay}
                    className={cx(
                      'inline-flex h-8 items-center gap-2 rounded-full px-3 text-xs font-medium ring-1 transition duration-200 ease-settle active:scale-[0.97] active:duration-100',
                      autoplayNext
                        ? 'bg-white/15 text-white ring-white/25 hover:bg-white/20'
                        : 'bg-white/[0.04] text-mist-300 ring-white/10 hover:bg-white/[0.08] hover:text-white',
                    )}
                  >
                    <span
                      className={cx(
                        'relative h-4 w-7 rounded-full transition duration-200 ease-settle',
                        autoplayNext ? 'bg-iris-400' : 'bg-ink-600',
                      )}
                    >
                      <span
                        className={cx(
                          'absolute top-0.5 h-3 w-3 rounded-full bg-white shadow transition-all duration-200 ease-settle',
                          autoplayNext ? 'left-3.5' : 'left-0.5',
                        )}
                      />
                    </span>
                    Autoplay next
                  </button>
                  {knownTitle && (
                    <button
                      type="button"
                      aria-pressed={inList}
                      onClick={toggleList}
                      className={cx(
                        'inline-flex h-8 items-center gap-2 rounded-full px-3 text-xs font-medium ring-1 transition duration-200 ease-settle active:scale-[0.97] active:duration-100',
                        inList
                          ? 'bg-mint-500/10 text-mint-200 ring-mint-400/25 hover:bg-mint-500/15'
                          : 'bg-white/[0.04] text-mist-300 ring-white/10 hover:bg-white/[0.08] hover:text-white',
                      )}
                    >
                      {inList ? (
                        <BookmarkCheck className="h-3.5 w-3.5" />
                      ) : (
                        <Bookmark className="h-3.5 w-3.5" />
                      )}
                      {inList ? 'In list' : 'Add to list'}
                    </button>
                  )}
                </div>
              </div>
            </div>

            <section className="relative mt-5 animate-fade-up overflow-hidden rounded-3xl bg-white/[0.03] p-4 ring-1 ring-white/5 sm:p-5">
              <div
                aria-hidden
                className="pointer-events-none absolute inset-x-6 top-0 h-px bg-gradient-to-r from-transparent via-white/15 to-transparent"
              />
              <div
                aria-hidden
                className="pointer-events-none absolute -top-28 right-[-3rem] h-64 w-64 rounded-full bg-iris-500/[0.07] blur-[90px]"
              />
              <div className="relative flex flex-wrap items-center justify-between gap-3">
                <div className="flex items-center gap-2.5">
                  <span className="flex h-8 w-8 shrink-0 items-center justify-center rounded-xl bg-white/[0.06] ring-1 ring-white/10">
                    <ServerIcon className="h-4 w-4 text-mist-200" />
                  </span>
                  <div>
                    <h2 className="font-display text-sm font-bold uppercase tracking-[0.14em] text-white">
                      Servers
                    </h2>
                    <p className="mt-0.5 text-[11px] text-mist-500">
                      {serversFor === episodeId && servers.length > 0
                        ? `${servers.length} ${servers.length === 1 ? 'source' : 'sources'} for this episode`
                        : serversLoading
                          ? 'Fetching servers…'
                          : serversError
                            ? 'Could not load servers'
                            : 'No servers available'}
                    </p>
                  </div>
                </div>
                {failure ? (
                  <span className="inline-flex max-w-full items-center gap-1.5 truncate rounded-full bg-coral-500/10 px-3 py-1 text-[11px] font-semibold text-coral-300 ring-1 ring-coral-500/20">
                    <AlertTriangle className="h-3 w-3 shrink-0" />
                    No working server
                  </span>
                ) : (
                  serverReady && (
                    <span className="inline-flex max-w-full items-center gap-1.5 truncate rounded-full bg-mint-500/10 px-3 py-1 text-[11px] font-semibold text-mint-300 ring-1 ring-mint-400/20">
                      <span className="relative flex h-1.5 w-1.5 shrink-0">
                        <span className="absolute inline-flex h-full w-full animate-ping rounded-full bg-mint-400 opacity-60" />
                        <span className="relative inline-flex h-1.5 w-1.5 rounded-full bg-mint-400" />
                      </span>
                      <span className="truncate">{servers[activeIdx].name}</span>
                    </span>
                  )
                )}
              </div>

              {serversFor === episodeId && servers.length > 0 ? (
                <div className="relative mt-4 space-y-3">
                  {serverGroups.map(([type, list]) => (
                    <div key={type} className="flex flex-wrap items-center gap-2">
                      <span className="w-11 shrink-0 text-[10px] font-bold uppercase tracking-[0.14em] text-mist-500">
                        {SERVER_TYPE_LABEL[type] ?? type}
                      </span>
                      <div
                        role="group"
                        aria-label={`${SERVER_TYPE_LABEL[type] ?? type} servers`}
                        className="flex min-w-0 flex-wrap items-center gap-2"
                      >
                        {list.map(({ server, idx }) => {
                          const active = idx === activeIdx
                          return (
                            <button
                              key={`${server.url}-${idx}`}
                              type="button"
                              aria-pressed={active}
                              onClick={() => selectServer(idx)}
                              className={cx(
                                'inline-flex max-w-full items-center gap-2 truncate rounded-full px-3.5 py-1.5 text-xs font-medium ring-1 transition duration-200 ease-settle active:scale-95',
                                active
                                  ? 'bg-white text-ink-950 ring-white shadow-lg shadow-white/10'
                                  : 'bg-white/[0.04] text-mist-200 ring-white/10 hover:bg-white/[0.09] hover:text-white hover:ring-white/25',
                              )}
                            >
                              <span
                                className={cx(
                                  'h-1.5 w-1.5 shrink-0 rounded-full',
                                  active ? 'bg-ink-950/60' : 'bg-mist-500',
                                )}
                              />
                              <span className="truncate">{server.name}</span>
                            </button>
                          )
                        })}
                      </div>
                    </div>
                  ))}
                  <div className="border-t border-white/5 pt-3">
                    <p className="flex items-center gap-1.5 text-[11px] text-mist-500">
                      <Info className="h-3.5 w-3.5 shrink-0" />
                      If a server fails, the next one is tried automatically.
                    </p>
                  </div>
                  {fallbackNote && (
                    <p
                      role="status"
                      className="flex items-center gap-2 rounded-xl bg-iris-500/10 px-3 py-2 text-[11px] font-medium text-iris-200 ring-1 ring-iris-400/20"
                    >
                      <RotateCw className="h-3.5 w-3.5 shrink-0 animate-spin" />
                      {fallbackNote}
                    </p>
                  )}
                </div>
              ) : (
                <p className="relative mt-3 text-xs text-mist-500">
                  {serversLoading
                    ? 'Fetching servers…'
                    : serversError
                      ? 'Servers could not be loaded for this episode.'
                      : 'Waiting for episode…'}
                </p>
              )}
            </section>

            {nextEp && (
              <section className="relative mt-4 animate-fade-up overflow-hidden rounded-3xl bg-white/[0.03] p-4 ring-1 ring-white/5 sm:p-5">
                <div
                  aria-hidden
                  className="pointer-events-none absolute inset-x-6 top-0 h-px bg-gradient-to-r from-transparent via-white/15 to-transparent"
                />
                <div className="relative flex flex-wrap items-center gap-4">
                  <button
                    type="button"
                    onClick={() => goToEpisode(nextEp)}
                    aria-label={`Play next episode: ${nextEp.title || `Episode ${nextEp.number}`}`}
                    className="group relative aspect-video w-28 shrink-0 overflow-hidden rounded-xl bg-ink-800 ring-1 ring-white/10 transition duration-200 ease-settle hover:ring-white/30 sm:w-44"
                  >
                    {nextEp.image ?? item?.image ? (
                      <>
                        <Poster
                          src={nextEp.image ?? item?.image}
                          alt=""
                          title={`Episode ${nextEp.number}`}
                          className="transition duration-500 ease-settle group-hover:scale-[1.04]"
                        />
                        <span
                          aria-hidden
                          className="absolute inset-0 bg-gradient-to-t from-ink-950/85 via-ink-950/10 to-transparent"
                        />
                        <span className="absolute bottom-1.5 left-1.5 rounded-full bg-ink-950/75 px-2 py-0.5 text-[10px] font-bold text-white ring-1 ring-white/15 backdrop-blur">
                          EP {nextEp.number || '–'}
                        </span>
                      </>
                    ) : (
                      <span className="flex h-full w-full items-center justify-center bg-gradient-to-br from-iris-500/20 via-ink-800 to-ink-900 font-display text-xl font-extrabold text-mist-300">
                        EP {nextEp.number || '–'}
                      </span>
                    )}
                    <span className="absolute inset-0 flex items-center justify-center">
                      <span className="flex h-9 w-9 scale-90 items-center justify-center rounded-full bg-white/90 text-ink-950 opacity-0 shadow-lg transition duration-200 ease-settle group-hover:scale-100 group-hover:opacity-100">
                        <Play className="h-4 w-4 translate-x-0.5 fill-current" />
                      </span>
                    </span>
                  </button>
                  <div className="min-w-0 flex-1 basis-40">
                    <p className="text-[10px] font-bold uppercase tracking-[0.2em] text-iris-300">
                      Up next
                    </p>
                    <h3 className="mt-1 line-clamp-2 font-display text-lg font-bold leading-snug text-white">
                      {nextEp.title || `Episode ${nextEp.number}`}
                    </h3>
                    <p className="mt-1 text-xs text-mist-400">
                      {autoplayNext
                        ? 'Plays automatically when this episode ends'
                        : 'Autoplay is off — start it manually'}
                    </p>
                  </div>
                  <Button
                    size="sm"
                    variant="secondary"
                    className="w-full sm:w-auto"
                    onClick={() => goToEpisode(nextEp)}
                  >
                    <Play className="h-3.5 w-3.5 fill-current" />
                    Play next
                  </Button>
                </div>
              </section>
            )}
          </div>

          <aside className="relative flex flex-col overflow-hidden rounded-3xl bg-white/[0.03] ring-1 ring-white/5 lg:sticky lg:top-20 lg:max-h-[calc(100dvh-6rem)] lg:self-start">
            <div
              aria-hidden
              className="pointer-events-none absolute inset-x-6 top-0 h-px bg-gradient-to-r from-transparent via-white/15 to-transparent"
            />
            <div
              aria-hidden
              className="pointer-events-none absolute -top-24 right-[-4rem] h-56 w-56 rounded-full bg-white/[0.04] blur-[90px]"
            />
            <div className="relative border-b border-white/5 px-4 pb-3 pt-4 sm:px-5">
              <div className="flex items-center justify-between gap-2">
                <div className="flex min-w-0 items-center gap-2.5">
                  <span className="flex h-8 w-8 shrink-0 items-center justify-center rounded-xl bg-white/[0.06] ring-1 ring-white/10">
                    <ListVideo className="h-4 w-4 text-mist-200" />
                  </span>
                  <div className="min-w-0">
                    <h2 className="font-display text-sm font-bold uppercase tracking-[0.14em] text-white">
                      Episodes
                    </h2>
                    <p className="mt-0.5 text-[11px] text-mist-500">
                      {orderedEpisodes.length > 0
                        ? `${orderedEpisodes.length} ${orderedEpisodes.length === 1 ? 'episode' : 'episodes'}`
                        : episodesLoading
                          ? 'Loading…'
                          : 'None available'}
                    </p>
                  </div>
                </div>
                {orderedEpisodes.length > 0 && (
                  <form onSubmit={jumpToEpisode} className="flex shrink-0 items-center gap-1.5">
                    <input
                      type="number"
                      inputMode="numeric"
                      min={1}
                      value={jumpValue}
                      onChange={(e) => {
                        setJumpValue(e.target.value)
                        setJumpMiss(false)
                      }}
                      placeholder="Ep #"
                      aria-label="Jump to episode"
                      aria-invalid={jumpMiss || undefined}
                      title={jumpMiss ? 'No episode with that number' : undefined}
                      className={cx(
                        'h-8 w-16 rounded-full bg-white/[0.06] px-3 text-xs text-mist-100 outline-none ring-1 transition duration-200 ease-settle placeholder:text-mist-500 focus:ring-iris-400/60',
                        jumpMiss ? 'ring-coral-400/70' : 'ring-white/10',
                      )}
                    />
                    <button
                      type="submit"
                      className="h-8 rounded-full bg-white/[0.06] px-3 text-xs font-medium text-mist-200 ring-1 ring-white/10 transition duration-200 ease-settle hover:bg-white/10 hover:text-white active:scale-[0.97] active:duration-100"
                    >
                      Go
                    </button>
                  </form>
                )}
              </div>
              {orderedEpisodes.length > 0 && (
                <div className="mt-3 flex items-center gap-2.5">
                  <div className="h-1 flex-1 overflow-hidden rounded-full bg-white/10">
                    <div
                      className="h-full rounded-full bg-gradient-to-r from-iris-400 to-mint-400 transition-[width] duration-500 ease-settle"
                      style={{ width: `${watchedPct}%` }}
                    />
                  </div>
                  <span className="text-[10px] font-semibold tabular-nums text-mist-400">
                    {completedCount}/{orderedEpisodes.length} watched
                  </span>
                </div>
              )}
            </div>

            {episodesError ? (
              <div className="relative p-4">
                <ErrorNote
                  message={episodesError}
                  onRetry={
                    isRetryableError(episodesError)
                      ? () => {
                          setEpisodesFor('')
                          setEpisodesNonce((n) => n + 1)
                        }
                      : undefined
                  }
                />
              </div>
            ) : episodesLoading || (episodesFor !== episodesKey && !dataOnly) ? (
              <div className="relative space-y-1.5 p-4">
                {Array.from({ length: 8 }).map((_, i) => (
                  <div key={i} className="skeleton h-16 rounded-2xl" />
                ))}
              </div>
            ) : orderedEpisodes.length === 0 ? (
              <p className="relative p-4 text-xs text-mist-500">No episode list available.</p>
            ) : (
              <div
                ref={listRef}
                className="thin-scrollbar relative min-h-0 max-h-[62vh] flex-1 space-y-1 overflow-y-auto p-3 lg:max-h-none"
              >
                {winStart > 0 && (
                  <button
                    type="button"
                    onClick={() => setWin({ ep: episodeId, start: Math.max(0, winStart - WINDOW) })}
                    className="group flex w-full items-center justify-center gap-1.5 rounded-xl bg-white/[0.04] px-3 py-2 text-center text-xs font-medium text-mist-300 ring-1 ring-white/5 transition duration-200 ease-settle hover:bg-white/[0.08] hover:text-white active:scale-[0.99] active:duration-100"
                  >
                    <ChevronUp className="h-3.5 w-3.5 text-mist-500 transition duration-200 group-hover:text-white" />
                    Show earlier episodes (1–{winStart})
                  </button>
                )}
                {winEpisodes.map((ep) => {
                  const active = ep.id === episodeId
                  const epProgress = progressByEp.get(ep.id)
                  const genericTitle = /^episode\s*\d+$/i.test(ep.title.trim())
                  return (
                    <button
                      key={ep.id}
                      ref={active ? activeEpRef : undefined}
                      type="button"
                      onClick={() => goToEpisode(ep)}
                      aria-current={active ? 'true' : undefined}
                      className={cx(
                        'group relative flex w-full items-center gap-3 overflow-hidden rounded-2xl px-2 py-1.5 text-left transition duration-200 ease-settle active:scale-[0.99]',
                        active
                          ? 'bg-gradient-to-r from-iris-500/20 via-white/[0.07] to-transparent ring-1 ring-iris-400/25'
                          : 'hover:bg-white/[0.06]',
                      )}
                    >
                      {active && (
                        <span
                          aria-hidden
                          className="absolute inset-y-2 left-0 w-0.5 rounded-full bg-iris-300"
                        />
                      )}
                      <EpisodeThumb ep={ep} active={active} pct={epProgress?.pct} />
                      <span className="min-w-0 flex-1">
                        <span
                          className={cx(
                            'block truncate text-sm font-medium transition duration-200 ease-settle',
                            active ? 'text-white' : 'text-mist-200 group-hover:text-white',
                          )}
                        >
                          {ep.title || `Episode ${ep.number}`}
                        </span>
                        {(!genericTitle || epProgress) && (
                          <span className="mt-0.5 flex items-center gap-2 text-[11px] text-mist-500">
                            {!genericTitle && (
                              <span
                                className={cx(
                                  'font-display font-bold',
                                  active ? 'text-iris-200' : 'text-mist-400',
                                )}
                              >
                                EP {ep.number || '–'}
                              </span>
                            )}
                            {epProgress?.completed ? (
                              <span className="inline-flex items-center gap-1 text-mint-400">
                                <Check className="h-3 w-3" />
                                Watched
                              </span>
                            ) : epProgress ? (
                              <span className="text-iris-200">
                                {epProgress.pct > 0 ? `${epProgress.pct}%` : 'In progress'}
                              </span>
                            ) : null}
                          </span>
                        )}
                      </span>
                      {active ? (
                        isPlaying ? (
                          <Equalizer />
                        ) : (
                          <Play className="h-3.5 w-3.5 shrink-0 fill-current text-iris-300" />
                        )
                      ) : (
                        <Play className="h-3.5 w-3.5 shrink-0 fill-current text-mist-400 opacity-0 transition duration-200 ease-settle group-hover:opacity-100" />
                      )}
                    </button>
                  )
                })}
                {winStart + WINDOW < totalEpisodes && (
                  <button
                    type="button"
                    onClick={() => setWin({ ep: episodeId, start: winStart + WINDOW })}
                    className="group flex w-full items-center justify-center gap-1.5 rounded-xl bg-white/[0.04] px-3 py-2 text-center text-xs font-medium text-mist-300 ring-1 ring-white/5 transition duration-200 ease-settle hover:bg-white/[0.08] hover:text-white active:scale-[0.99] active:duration-100"
                  >
                    Show later episodes ({winStart + WINDOW + 1}–{totalEpisodes})
                    <ChevronDown className="h-3.5 w-3.5 text-mist-500 transition duration-200 group-hover:text-white" />
                  </button>
                )}
              </div>
            )}
          </aside>
        </div>
      </div>
    </div>
  )
}
