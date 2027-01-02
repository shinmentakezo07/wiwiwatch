import { useCallback, useEffect, useRef, useState } from 'react'
import { api } from './api'
import type { UnifiedResult } from './types'

const PER_PAGE = 18

export interface CatalogState {
  items: UnifiedResult[]
  loading: boolean
  loadingMore: boolean
  hasMore: boolean
  errors?: Record<string, string>
  error: string | null
  loadMore: () => void
  reload: () => void
}

// useCatalogSection fetches one unified catalog section page by page,
// deduping titles that show up again on later pages.
export function useCatalogSection(section: string, providers?: string): CatalogState {
  const [items, setItems] = useState<UnifiedResult[]>([])
  const [page, setPage] = useState(0)
  const [hasMore, setHasMore] = useState(false)
  const [loading, setLoading] = useState(true)
  const [loadingMore, setLoadingMore] = useState(false)
  const [errors, setErrors] = useState<Record<string, string> | undefined>()
  const [error, setError] = useState<string | null>(null)
  const [nonce, setNonce] = useState(0)
  const seen = useRef<Set<string>>(new Set())
  const abortRef = useRef<AbortController | null>(null)

  useEffect(() => {
    const ctrl = new AbortController()
    abortRef.current?.abort()
    abortRef.current = ctrl
    seen.current = new Set()
    setLoading(true)
    setError(null)
    setErrors(undefined)
    setItems([])
    setPage(0)
    setHasMore(false)
    api
      .catalog(section, { page: 1, perPage: PER_PAGE, providers }, ctrl.signal)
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
  }, [section, providers, nonce])

  const loadMore = useCallback(() => {
    if (loading || loadingMore || !hasMore) return
    const next = page + 1
    setLoadingMore(true)
    api
      .catalog(section, { page: next, perPage: PER_PAGE, providers })
      .then((res) => {
        const fresh = res.results.filter((r) => {
          const key = r.normalizedTitle || r.title
          if (seen.current.has(key)) return false
          seen.current.add(key)
          return true
        })
        setItems((prev) => [...prev, ...fresh])
        setHasMore(res.hasMore)
        setPage(next)
        setErrors(res.errors)
      })
      .catch((e: Error) => setErrors((prev) => ({ ...prev, page: e.message })))
      .finally(() => setLoadingMore(false))
  }, [loading, loadingMore, hasMore, page, section, providers])

  const reload = useCallback(() => setNonce((n) => n + 1), [])

  return { items, loading, loadingMore, hasMore, errors, error, loadMore, reload }
}
