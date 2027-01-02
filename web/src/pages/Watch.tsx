import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { Link, useLocation, useNavigate, useParams } from 'react-router-dom'
import {
  AlertTriangle,
  ArrowLeft,
  Check,
  ListVideo,
  Play,
  RotateCw,
  Server as ServerIcon,
  SkipBack,
  SkipForward,
} from 'lucide-react'
import { Player } from '../components/Player'
import { Button, ErrorNote, Spinner } from '../components/ui'
import { api } from '../lib/api'
import {
  getProgress,
  loadAnimeMeta,
  loadAutoplayNext,
  loadProgressMap,
  loadWatchSnapshot,
  saveAutoplayNext,
  saveProgress,
  saveWatchSnapshot,
  upsertHistory,
  userReady,
} from '../lib/storage'
import type { Episode, Server, UnifiedResult } from '../lib/types'
import { cx, isDataProvider, providerMeta } from '../lib/utils'

interface WatchState {
  item?: UnifiedResult
  episode?: Episode
  episodes?: Episode[]
}

export function Watch() {
  const { provider = '', animeId = '', episodeId = '' } = useParams()
  const location = useLocation()
  const navigate = useNavigate()
  const routeState = (location.state as WatchState | null) ?? null
  const snapshotKey = `${provider}:${animeId}:${episodeId}`
  const episodesKey = `${provider}:${animeId}`
  const detailLink = `/anime/${encodeURIComponent(provider)}/${encodeURIComponent(animeId)}`

  const snapshot = useMemo(() => loadWatchSnapshot(snapshotKey), [snapshotKey])
  const routeItem = routeState?.item
  const item = useMemo<UnifiedResult | undefined>(
    () => routeItem ?? loadAnimeMeta(provider, animeId) ?? snapshot?.item ?? undefined,
    [routeItem, provider, animeId, snapshot],
  )
  const slug = item?.providers[provider]?.slug

  // Metadata providers (anilist/jikan) can't play: bounce to the detail page,
  // which jumps to the first streaming source carrying the title.
  const dataOnly = isDataProvider(provider)
  useEffect(() => {
    if (!dataOnly) return
    navigate(detailLink, { replace: true, state: item ? { item } : undefined })
  }, [dataOnly, detailLink, navigate, item])

  /* ---------------- episodes ---------------- */
  const [episodes, setEpisodes] = useState<Episode[]>(
    () => routeState?.episodes ?? snapshot?.episodes ?? [],
  )
  const [episodesFor, setEpisodesFor] = useState<string>(() =>
    (routeState?.episodes ?? snapshot?.episodes)?.length ? episodesKey : '',
  )
  const [episodesLoading, setEpisodesLoading] = useState(false)
  const [episodesError, setEpisodesError] = useState<string | null>(null)
  const [episodesNonce, setEpisodesNonce] = useState(0)

  useEffect(() => {
    if (episodesFor === episodesKey || dataOnly) return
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
      .episodes(provider, animeId, { slug, title: item?.title }, ctrl.signal)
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
  }, [episodesKey, episodesFor, provider, animeId, slug, routeState, snapshot, episodesNonce])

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
  const triedRef = useRef<Set<number>>(new Set())
  const triesRef = useRef(0)

  useEffect(() => {
    if (dataOnly) return
    const ctrl = new AbortController()
    setServers([])
    setServersFor('')
    setServersLoading(true)
    setServersError(null)
    setFailure(null)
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
  }, [provider, episodeId, serversNonce])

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
      if (nextIdx === -1 || triesRef.current >= 4) {
        setFailure(reason)
        return
      }
      triesRef.current += 1
      triedRef.current.add(nextIdx)
      setActiveIdx(nextIdx)
    },
    [servers],
  )

  const selectServer = (idx: number) => {
    triedRef.current = new Set([idx])
    triesRef.current = 0
    setFailure(null)
    setActiveIdx(idx)
    setAttempt((a) => a + 1)
  }

  /* ---------------- resume + progress ---------------- */
  const [resume, setResume] = useState(() => ({
    key: snapshotKey,
    time: getProgress(provider, episodeId)?.time ?? 0,
  }))
  const [userTick, setUserTick] = useState(0)
  const storedResume = useMemo(
    () => getProgress(provider, episodeId)?.time ?? 0,
    // userTick re-reads server-side progress once hydration lands.
    [provider, episodeId, userTick],
  )
  const resumeAt = resume.key === snapshotKey ? resume.time : storedResume

  // Progress/autoplay live server-side; re-read when the first fetch settles
  // so a hard load still resumes and honors the saved toggle.
  useEffect(() => {
    userReady().then(() => {
      setUserTick((t) => t + 1)
      setAutoplayNext(loadAutoplayNext())
      setResume((r) =>
        r.key === snapshotKey && r.time === 0
          ? { key: snapshotKey, time: getProgress(provider, episodeId)?.time ?? 0 }
          : r,
      )
    })
  }, [snapshotKey, provider, episodeId])

  const itemRef = useRef(item)
  itemRef.current = item
  const episodeRef = useRef(episode)
  episodeRef.current = episode

  const onProgress = useCallback(
    (time: number, duration: number) => {
      saveProgress(provider, episodeId, time, duration)
      setResume({ key: snapshotKey, time })
      const it = itemRef.current
      const ep = episodeRef.current
      upsertHistory({
        provider,
        animeId,
        title: it?.title ?? ep.title,
        image: it?.image,
        episodeId,
        episodeNumber: ep.number,
        episodeTitle: ep.title,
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
    setAutoplayNext((v) => {
      const next = !v
      saveAutoplayNext(next)
      return next
    })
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

  const watchedIds = useMemo(() => {
    const set = new Set<string>()
    if (episodesFor !== episodesKey) return set
    const progress = loadProgressMap(provider)
    for (const ep of episodes) {
      const p = progress.get(ep.id)
      if (p && p.time > 5 && (p.duration === 0 || p.time < p.duration - 5)) set.add(ep.id)
    }
    return set
  }, [episodes, episodesFor, episodesKey, provider, episodeId, userTick])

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

  const meta = providerMeta(provider)

  return (
    <div className="relative mx-auto w-full max-w-[1440px] px-4 pb-16 pt-6 md:px-8">
      {item?.image && (
        <div aria-hidden className="pointer-events-none absolute inset-x-0 top-0 -z-10 h-[560px] overflow-hidden">
          <img
            src={item.image}
            alt=""
            className="h-full w-full scale-110 object-cover opacity-[0.13] grayscale blur-3xl"
          />
          <div className="absolute inset-0 bg-gradient-to-b from-transparent via-ink-950/40 to-ink-950" />
        </div>
      )}
      <div className="mb-5 flex flex-wrap items-center gap-3">
        <Link
          to={detailLink}
          state={{ item }}
          className="inline-flex items-center gap-1.5 rounded-full px-3 py-1.5 text-sm text-mist-300 transition duration-200 ease-settle hover:bg-white/10 hover:text-white"
        >
          <ArrowLeft className="h-4 w-4" />
          Details
        </Link>
        <span
          className={cx(
            'inline-flex items-center gap-1.5 rounded-full px-2.5 py-1 text-[11px] font-semibold ring-1',
            meta.chip,
          )}
        >
          <span className={cx('h-1.5 w-1.5 rounded-full', meta.dot)} />
          {meta.label}
        </span>
        <span className="min-w-0 truncate text-sm text-mist-400">
          {item?.title ?? episode.title}
        </span>
      </div>

      <div className="grid grid-cols-1 gap-6 lg:grid-cols-[minmax(0,1fr)_360px]">
        <div className="min-w-0">
          <div className="relative aspect-video w-full overflow-hidden rounded-2xl bg-black shadow-2xl shadow-ink-950/60 ring-1 ring-white/10">
            {failure ? (
              <div className="flex h-full w-full animate-fade-in flex-col items-center justify-center gap-3 px-6 text-center">
                <AlertTriangle className="h-8 w-8 text-mist-200" />
                <p className="max-w-md text-sm text-mist-200">
                  Playback failed on every server tried — {failure}
                </p>
                <Button variant="secondary" size="sm" onClick={() => selectServer(activeIdx)}>
                  <RotateCw className="h-3.5 w-3.5" />
                  Retry this server
                </Button>
              </div>
            ) : serversLoading ? (
              <div className="flex h-full w-full flex-col items-center justify-center gap-3">
                <Spinner className="h-7 w-7" />
                <p className="text-sm text-mist-300">Loading servers…</p>
              </div>
            ) : serversError ? (
              <div className="flex h-full w-full items-center justify-center p-6">
                <ErrorNote
                  className="max-w-md"
                  message={serversError}
                  onRetry={() => setServersNonce((n) => n + 1)}
                />
              </div>
            ) : serverReady ? (
              <Player
                provider={provider}
                server={servers[activeIdx]}
                episodeKey={`${provider}:${episodeId}`}
                serverKey={`${episodeId}:${activeIdx}:${attempt}`}
                resumeAt={resumeAt}
                onProgress={onProgress}
                onEnded={handleEnded}
                onFail={handleFail}
              />
            ) : (
              <div className="flex h-full w-full items-center justify-center">
                <Spinner className="h-7 w-7" />
              </div>
            )}
          </div>

          <div className="mt-4 flex animate-fade-up flex-wrap items-start justify-between gap-4">
            <div className="min-w-0">
              <h1 className="font-display text-2xl font-bold tracking-tight text-white sm:text-3xl">
                {episode.title || (episode.number ? `Episode ${episode.number}` : 'Now playing')}
              </h1>
              <p className="mt-1 line-clamp-1 text-sm text-mist-400">
                {item?.title ?? 'Unknown title'}
              </p>
            </div>

            <div className="flex flex-wrap items-center gap-2">
              <Button
                variant="secondary"
                size="sm"
                disabled={!prevEp}
                onClick={() => prevEp && goToEpisode(prevEp)}
              >
                <SkipBack className="h-3.5 w-3.5" />
                Prev
              </Button>
              <Button
                variant="secondary"
                size="sm"
                disabled={!nextEp}
                onClick={() => nextEp && goToEpisode(nextEp)}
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
                  'inline-flex h-8 items-center gap-2 rounded-full px-3.5 text-xs font-medium ring-1 transition duration-200 ease-settle active:scale-[0.97] active:duration-100',
                  autoplayNext
                    ? 'bg-white/20 text-white ring-white/40'
                    : 'bg-white/[0.06] text-mist-300 ring-white/10 hover:bg-white/10',
                )}
              >
                <span
                  className={cx(
                    'relative h-3.5 w-6 rounded-full transition duration-200 ease-settle',
                    autoplayNext ? 'bg-white' : 'bg-ink-600',
                  )}
                >
                  <span
                    className={cx(
                      'absolute top-0.5 h-2.5 w-2.5 rounded-full transition-all duration-200 ease-settle',
                      autoplayNext ? 'left-3 bg-ink-950' : 'left-0.5 bg-white',
                    )}
                  />
                </span>
                Autoplay next
              </button>
            </div>
          </div>

          <div className="mt-4 rounded-2xl bg-white/[0.03] p-4 ring-1 ring-white/5">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <h2 className="flex items-center gap-2 font-display text-sm font-bold uppercase tracking-[0.14em] text-white">
                <ServerIcon className="h-4 w-4 text-mist-300" />
                Servers
              </h2>
              {serverReady && (
                <span className="text-xs text-mist-400">{servers[activeIdx].name}</span>
              )}
            </div>

            {serversFor === episodeId && servers.length > 0 ? (
              <div className="mt-3 space-y-3">
                {serverGroups.map(([type, list]) => (
                  <div key={type} className="flex flex-wrap items-center gap-2">
                    <span className="w-10 shrink-0 text-[11px] font-semibold uppercase tracking-wider text-mist-500">
                      {type}
                    </span>
                    {list.map(({ server, idx }) => (
                      <button
                        key={`${server.url}-${idx}`}
                        type="button"
                        onClick={() => selectServer(idx)}
                        className={cx(
                          'max-w-full truncate rounded-full px-3.5 py-1.5 text-xs font-medium transition duration-200 ease-settle active:scale-95',
                          idx === activeIdx && !failure
                            ? 'bg-white text-ink-950 shadow-md shadow-white/10'
                            : 'bg-white/[0.06] text-mist-200 ring-1 ring-white/10 hover:bg-white/10 hover:text-white',
                        )}
                      >
                        {server.name}
                      </button>
                    ))}
                  </div>
                ))}
                <p className="text-[11px] text-mist-500">
                  If a server fails to load, the next one is tried automatically.
                </p>
              </div>
            ) : (
              <p className="mt-2 text-xs text-mist-500">
                {serversLoading
                  ? 'Fetching servers…'
                  : serversError
                    ? 'No servers available.'
                    : 'Waiting for episode…'}
              </p>
            )}
          </div>
        </div>

        <aside className="rounded-2xl bg-white/[0.03] p-4 ring-1 ring-white/5 lg:sticky lg:top-20 lg:self-start">
          <div className="flex items-center justify-between gap-2">
            <h2 className="flex items-center gap-2 font-display text-sm font-bold uppercase tracking-[0.14em] text-white">
              <ListVideo className="h-4 w-4 text-mist-300" />
              Episodes
            </h2>
            <span className="text-xs text-mist-400">
              {orderedEpisodes.length || (episodesLoading ? 'Loading…' : 0)}
            </span>
          </div>

          {episodesError ? (
            <ErrorNote
              className="mt-3"
              message={episodesError}
              onRetry={() => {
                setEpisodesFor('')
                setEpisodesNonce((n) => n + 1)
              }}
            />
          ) : episodesLoading && orderedEpisodes.length === 0 ? (
            <div className="mt-3 space-y-1.5">
              {Array.from({ length: 8 }).map((_, i) => (
                <div key={i} className="skeleton h-9 rounded-xl" />
              ))}
            </div>
          ) : orderedEpisodes.length === 0 ? (
            <p className="mt-3 text-xs text-mist-500">No episode list available.</p>
          ) : (
            <div ref={listRef} className="thin-scrollbar relative mt-3 max-h-[62vh] space-y-1 overflow-y-auto pr-1">
              {winStart > 0 && (
                <button
                  type="button"
                  onClick={() => setWin({ ep: episodeId, start: Math.max(0, winStart - WINDOW) })}
                  className="mb-1 w-full rounded-xl bg-white/[0.04] px-3 py-2 text-center text-xs font-medium text-mist-300 ring-1 ring-white/5 transition duration-200 ease-settle active:scale-[0.99] active:duration-100 hover:bg-white/10 hover:text-white"
                >
                  Show earlier episodes (1–{winStart})
                </button>
              )}
              {winEpisodes.map((ep) => {
                const active = ep.id === episodeId
                return (
                  <button
                    key={ep.id}
                    ref={active ? activeEpRef : undefined}
                    type="button"
                    onClick={() => goToEpisode(ep)}
                    className={cx(
                      'flex w-full items-center gap-3 rounded-xl px-3 py-2 text-left text-sm transition duration-200 ease-settle active:scale-[0.99]',
                      active
                        ? 'bg-white/15 text-white ring-1 ring-white/30'
                        : 'text-mist-300 hover:bg-white/[0.06] hover:text-white',
                    )}
                  >
                    <span className="w-7 shrink-0 font-display text-xs font-bold text-mist-400">
                      {ep.number || '–'}
                    </span>
                    <span className="min-w-0 flex-1 truncate">
                      {ep.title || `Episode ${ep.number}`}
                    </span>
                    {watchedIds.has(ep.id) && (
                      <Check className="h-3.5 w-3.5 shrink-0 text-mint-400" />
                    )}
                    {active && <Play className="h-3.5 w-3.5 shrink-0 fill-current text-iris-300" />}
                  </button>
                )
              })}
              {winStart + WINDOW < totalEpisodes && (
                <button
                  type="button"
                  onClick={() => setWin({ ep: episodeId, start: winStart + WINDOW })}
                  className="mt-1 w-full rounded-xl bg-white/[0.04] px-3 py-2 text-center text-xs font-medium text-mist-300 ring-1 ring-white/5 transition duration-200 ease-settle active:scale-[0.99] active:duration-100 hover:bg-white/10 hover:text-white"
                >
                  Show later episodes ({winStart + WINDOW + 1}–{totalEpisodes})
                </button>
              )}
            </div>
          )}
        </aside>
      </div>
    </div>
  )
}
