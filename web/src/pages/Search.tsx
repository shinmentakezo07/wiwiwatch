import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { useSearchParams } from 'react-router-dom'
import { Search as SearchIcon } from 'lucide-react'
import { AnimeCard } from '../components/AnimeCard'
import { Button, ErrorNote, Skeleton } from '../components/ui'
import { api, loadProviders } from '../lib/api'
import { loadRecents, rememberSearch, userReady } from '../lib/storage'
import type { ProviderInfo, UnifiedResult } from '../lib/types'
import { cx, errorSummary, isHiddenProvider, isRetryableError, providerMeta } from '../lib/utils'

const PER_PAGE = 24
const SUGGESTIONS = ['one piece', 'jujutsu kaisen', 'attack on titan', 'naruto', 'bleach', 'solo leveling']

export function SearchPage() {
  const [params, setParams] = useSearchParams()
  const q = (params.get('q') ?? '').trim()
  const requestedProvider = params.get('provider') ?? 'all'
  const provider = isHiddenProvider(requestedProvider) ? 'all' : requestedProvider

  const [providers, setProviders] = useState<ProviderInfo[]>([])
  const [items, setItems] = useState<UnifiedResult[]>([])
  const [page, setPage] = useState(0)
  const [hasMore, setHasMore] = useState(false)
  const [loading, setLoading] = useState(() => q.length > 0)
  const [loadingMore, setLoadingMore] = useState(false)
  const [errors, setErrors] = useState<Record<string, string> | undefined>()
  const [error, setError] = useState<string | null>(null)
  const [nonce, setNonce] = useState(0)
  const [recents, setRecents] = useState<string[]>(() => loadRecents())
  const seen = useRef<Set<string>>(new Set())
  const generation = useRef(0)
  const moreAbort = useRef<AbortController | null>(null)
  const requestKey = `${q}\0${provider}\0${nonce}`
  const requestKeyRef = useRef(requestKey)
  requestKeyRef.current = requestKey

  // Recents live server-side now; re-read once hydration lands.
  useEffect(() => {
    let alive = true
    userReady().then(() => {
      if (alive) setRecents(loadRecents())
    })
    return () => {
      alive = false
    }
  }, [])

  useEffect(() => {
    let alive = true
    loadProviders()
      .then((list) => {
        if (alive) setProviders(list)
      })
      .catch(() => {
        // Filter chips fall back to "All providers" if this fails.
      })
    return () => {
      alive = false
    }
  }, [])

  useEffect(() => {
    if (q.length < 2) return
    setRecents(rememberSearch(q))
  }, [q])

  useEffect(() => {
    generation.current += 1
    moreAbort.current?.abort()
    moreAbort.current = null
    setLoadingMore(false)
    if (!q) {
      setItems([])
      setLoading(false)
      setError(null)
      setErrors(undefined)
      setHasMore(false)
      setPage(0)
      return
    }
    const ctrl = new AbortController()
    seen.current = new Set()
    setLoading(true)
    setError(null)
    setErrors(undefined)
    setItems([])
    setHasMore(false)
    setPage(0)
    api
      .search(
        { q, providers: provider === 'all' ? undefined : provider, page: 1, perPage: PER_PAGE },
        ctrl.signal,
      )
      .then((res) => {
        if (ctrl.signal.aborted) return
        const fresh = res.results.filter((r) => {
          const key = r.normalizedTitle || r.title
          if (seen.current.has(key)) return false
          seen.current.add(key)
          return true
        })
        setItems(fresh)
        setHasMore(res.hasMore)
        setPage(1)
        setErrors(res.errors)
      })
      .catch((e: Error) => {
        if (!ctrl.signal.aborted) setError(e.message)
      })
      .finally(() => {
        if (!ctrl.signal.aborted) setLoading(false)
      })
    return () => ctrl.abort()
  }, [q, provider, nonce])

  useEffect(
    () => () => {
      moreAbort.current?.abort()
    },
    [],
  )

  const loadMore = useCallback(() => {
    if (!q || loading || loadingMore || !hasMore) return
    const gen = generation.current
    const key = requestKeyRef.current
    const next = page + 1
    const ctrl = new AbortController()
    moreAbort.current?.abort()
    moreAbort.current = ctrl
    setLoadingMore(true)
    api
      .search(
        {
          q,
          providers: provider === 'all' ? undefined : provider,
          page: next,
          perPage: PER_PAGE,
        },
        ctrl.signal,
      )
      .then((res) => {
        if (gen !== generation.current || key !== requestKeyRef.current || ctrl.signal.aborted)
          return
        const fresh = res.results.filter((r) => {
          const itemKey = r.normalizedTitle || r.title
          if (seen.current.has(itemKey)) return false
          seen.current.add(itemKey)
          return true
        })
        setItems((prev) => [...prev, ...fresh])
        setHasMore(res.hasMore)
        setPage(next)
        setErrors(res.errors)
      })
      .catch((e: Error) => {
        if (gen !== generation.current || key !== requestKeyRef.current || ctrl.signal.aborted)
          return
        setErrors((prev) => ({ ...prev, page: e.message }))
      })
      .finally(() => {
        if (gen !== generation.current || key !== requestKeyRef.current || ctrl.signal.aborted)
          return
        if (moreAbort.current === ctrl) moreAbort.current = null
        setLoadingMore(false)
      })
  }, [q, provider, loading, loadingMore, hasMore, page])

  const setProvider = (name: string) => {
    const next = new URLSearchParams(params)
    if (name === 'all') next.delete('provider')
    else next.set('provider', name)
    setParams(next, { replace: true })
  }

  const setQuery = (value: string) => {
    const next = new URLSearchParams(params)
    if (value) next.set('q', value)
    else next.delete('q')
    setParams(next)
  }

  const allFailed = !loading && !error && items.length === 0 && !!errors && Object.keys(errors).length > 0
  const partialErrors = items.length > 0 && errors && Object.keys(errors).length > 0
  const activeProviderName = useMemo(
    () => (provider === 'all' ? null : providerMeta(provider).label),
    [provider],
  )
  const retryable = !errors || Object.values(errors).some(isRetryableError)

  return (
    <div className="mx-auto w-full max-w-[1440px] px-4 pb-16 pt-8 md:px-8">
      <div className="flex flex-wrap items-end justify-between gap-4">
        <div>
          <h1 className="font-display text-3xl font-extrabold tracking-tight text-white sm:text-4xl">
            {q ? `Results for “${q}”` : 'Browse anime'}
          </h1>
          <p className="mt-2 text-sm text-mist-400">
            {q
              ? loading
                ? 'Searching every connected source…'
                : `${items.length} ${items.length === 1 ? 'title' : 'titles'}${activeProviderName ? ` on ${activeProviderName}` : ' across all sources'}`
              : 'Search by title. Results are deduplicated across sources, so one row shows every place a title is available.'}
          </p>
        </div>
      </div>

      <div className="no-scrollbar -mx-4 mt-6 flex gap-2 overflow-x-auto px-4 pb-1 md:mx-0 md:px-0">
        <button
          type="button"
          onClick={() => setProvider('all')}
          aria-pressed={provider === 'all'}
          className={cx(
            'shrink-0 rounded-full px-4 py-1.5 text-sm font-medium ring-1 transition duration-200 ease-settle active:scale-[0.97] active:duration-100',
            provider === 'all'
              ? 'bg-white text-ink-950 ring-white'
              : 'text-mist-300 ring-white/10 hover:bg-white/[0.06] hover:text-white',
          )}
        >
          All sources
        </button>
        {providers.map((p) => (
          <button
            key={p.name}
            type="button"
            onClick={() => setProvider(p.name)}
            aria-pressed={provider === p.name}
            className={cx(
              'inline-flex shrink-0 items-center gap-2 rounded-full px-4 py-1.5 text-sm font-medium ring-1 transition duration-200 ease-settle active:scale-[0.97] active:duration-100',
              provider === p.name
                ? 'bg-white text-ink-950 ring-white'
                : 'text-mist-300 ring-white/10 hover:bg-white/[0.06] hover:text-white',
            )}
          >
            <span className={cx('h-1.5 w-1.5 rounded-full', providerMeta(p.name).dot)} />
            {providerMeta(p.name).label}
          </button>
        ))}
      </div>

      <div className="mt-8">
        {!q ? (
          <div className="flex flex-col items-center justify-center rounded-3xl bg-white/[0.03] px-6 py-16 text-center ring-1 ring-white/5">
            <span className="flex h-14 w-14 items-center justify-center rounded-2xl bg-gradient-to-br from-iris-500/25 to-coral-500/20 text-iris-300 ring-1 ring-white/10">
              <SearchIcon className="h-6 w-6" />
            </span>
            <h2 className="mt-4 font-display text-xl font-bold text-white">What are you in the mood for?</h2>
            <p className="mt-1 max-w-md text-sm text-mist-400">
              Type a title in the search bar above, or start with one of these.
            </p>
            <div className="mt-5 flex flex-wrap justify-center gap-2">
              {SUGGESTIONS.map((s) => (
                <button
                  key={s}
                  type="button"
                  onClick={() => setQuery(s)}
                  className="rounded-full bg-white/[0.06] px-4 py-1.5 text-sm text-mist-200 ring-1 ring-white/10 transition duration-200 ease-settle hover:bg-white/10 hover:text-white active:scale-[0.97]"
                >
                  {s}
                </button>
              ))}
            </div>
            {recents.length > 0 && (
              <div className="mt-7">
                <p className="text-xs font-medium text-mist-500">Recent searches</p>
                <div className="mt-2 flex flex-wrap justify-center gap-2">
                  {recents.map((s) => (
                    <button
                      key={s}
                      type="button"
                      onClick={() => setQuery(s)}
                      className="rounded-full bg-iris-500/10 px-4 py-1.5 text-sm text-iris-200 ring-1 ring-iris-400/25 transition duration-200 ease-settle hover:bg-iris-500/20 hover:text-white active:scale-[0.97]"
                    >
                      {s}
                    </button>
                  ))}
                </div>
              </div>
            )}
          </div>
        ) : error ? (
          <ErrorNote
            message={`Search failed: ${error}`}
            onRetry={isRetryableError(error) ? () => setNonce((n) => n + 1) : undefined}
          />
        ) : allFailed ? (
          <ErrorNote
            message={`Every source failed — ${errorSummary(errors)}`}
            onRetry={retryable ? () => setNonce((n) => n + 1) : undefined}
          />
        ) : loading ? (
          <div className="grid grid-cols-2 gap-x-4 gap-y-7 sm:grid-cols-3 md:grid-cols-4 lg:grid-cols-5 xl:grid-cols-6">
            {Array.from({ length: 12 }).map((_, i) => (
              <div key={i}>
                <Skeleton className="aspect-[2/3] w-full" />
                <Skeleton className="mt-3 h-4 w-4/5 rounded-full" />
                <Skeleton className="mt-2 h-3 w-2/5 rounded-full" />
              </div>
            ))}
          </div>
        ) : items.length === 0 ? (
          <div className="flex flex-col items-center justify-center rounded-3xl bg-white/[0.03] px-6 py-16 text-center ring-1 ring-white/5">
            <h2 className="font-display text-xl font-bold text-white">No titles found for “{q}”</h2>
            <p className="mt-1 max-w-md text-sm text-mist-400">
              {provider === 'all'
                ? 'Try a shorter title or check the spelling.'
                : `Nothing matched on ${activeProviderName}. Other sources may have it.`}
            </p>
            {provider !== 'all' && (
              <Button className="mt-5" variant="secondary" onClick={() => setProvider('all')}>
                Search all sources
              </Button>
            )}
          </div>
        ) : (
          <>
            <div className="grid grid-cols-2 gap-x-4 gap-y-7 sm:grid-cols-3 md:grid-cols-4 lg:grid-cols-5 xl:grid-cols-6">
              {items.map((item, i) => (
                <div
                  key={item.normalizedTitle || item.title}
                  className="animate-fade-up"
                  style={{ animationDelay: `${Math.min(i, 11) * 35}ms` }}
                >
                  <AnimeCard item={item} titleAs="h2" />
                </div>
              ))}
            </div>

            {partialErrors && (
              <p className="mt-6 text-xs text-mist-500" title={errorSummary(errors)}>
                Some sources are unreachable right now: {Object.keys(errors!).join(', ')}
              </p>
            )}

            <div className="mt-10 flex justify-center">
              {hasMore ? (
                <Button variant="secondary" onClick={loadMore} loading={loadingMore}>
                  {loadingMore ? 'Loading more' : 'Load more results'}
                </Button>
              ) : (
                <p className="text-xs text-mist-500">That's everything we found.</p>
              )}
            </div>
          </>
        )}
      </div>
    </div>
  )
}
