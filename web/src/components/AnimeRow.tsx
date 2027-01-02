import { useRef } from 'react'
import { ChevronLeft, ChevronRight, Loader2 } from 'lucide-react'
import type { CatalogState } from '../lib/useCatalog'
import { useCatalogSection } from '../lib/useCatalog'
import { cx, errorSummary } from '../lib/utils'
import { AnimeCard, CardSkeleton } from './AnimeCard'
import { Button, ErrorNote } from './ui'

export function RowHeading({
  title,
  action,
}: {
  title: string
  action?: React.ReactNode
}) {
  return (
    <div className="mb-4 flex items-end justify-between gap-4">
      <div className="flex items-center gap-3">
        <span className="h-5 w-1 rounded-full bg-white" />
        <h2 className="font-display text-xl font-bold uppercase tracking-[0.08em] text-white sm:text-2xl">
          {title}
        </h2>
      </div>
      {action}
    </div>
  )
}

export function CatalogRow({
  title,
  state,
  id,
}: {
  title: string
  state: CatalogState
  id?: string
}) {
  const scroller = useRef<HTMLDivElement>(null)
  const { items, loading, loadingMore, hasMore, errors, error, loadMore, reload } = state

  const scrollBy = (dir: 1 | -1) => {
    const el = scroller.current
    if (!el) return
    el.scrollBy({ left: dir * Math.max(el.clientWidth * 0.8, 300), behavior: 'smooth' })
  }

  const allFailed = !loading && items.length === 0 && !!errors && Object.keys(errors).length > 0
  const partialErrors = items.length > 0 && errors && Object.keys(errors).length > 0

  return (
    <section id={id} className="scroll-mt-24">
      <RowHeading
        title={title}
        action={
          <div className="flex items-center gap-1.5">
            {hasMore && (
              <Button size="sm" variant="ghost" onClick={loadMore} loading={loadingMore}>
                {loadingMore ? 'Loading' : 'Load more'}
              </Button>
            )}
            <button
              type="button"
              aria-label="Scroll left"
              onClick={() => scrollBy(-1)}
              className="hidden h-10 w-10 items-center justify-center rounded-full text-mist-300 ring-1 ring-white/10 transition duration-200 ease-settle active:scale-[0.97] active:duration-100 hover:bg-white/10 hover:text-white md:flex"
            >
              <ChevronLeft className="h-4 w-4" />
            </button>
            <button
              type="button"
              aria-label="Scroll right"
              onClick={() => scrollBy(1)}
              className="hidden h-10 w-10 items-center justify-center rounded-full text-mist-300 ring-1 ring-white/10 transition duration-200 ease-settle active:scale-[0.97] active:duration-100 hover:bg-white/10 hover:text-white md:flex"
            >
              <ChevronRight className="h-4 w-4" />
            </button>
          </div>
        }
      />

      {error ? (
        <ErrorNote message={`Could not load ${title.toLowerCase()}: ${error}`} onRetry={reload} />
      ) : allFailed ? (
        <ErrorNote
          message={`Providers failed — ${errorSummary(errors)}`}
          onRetry={reload}
        />
      ) : loading ? (
        <div className="flex gap-4 overflow-hidden">
          {Array.from({ length: 7 }).map((_, i) => (
            <CardSkeleton key={i} />
          ))}
        </div>
      ) : items.length === 0 ? (
        <p className="rounded-2xl bg-white/[0.03] px-4 py-6 text-sm text-mist-400 ring-1 ring-white/5">
          Nothing in this section right now.
        </p>
      ) : (
        <>
          <div
            ref={scroller}
            className="no-scrollbar -mx-4 flex snap-x gap-4 overflow-x-auto scroll-px-4 px-4 pb-2 md:-mx-8 md:scroll-px-8 md:px-8"
          >
            {items.map((item, i) => (
              <div
                key={item.normalizedTitle || item.title}
                className="w-[150px] shrink-0 animate-fade-up snap-start sm:w-[170px] md:w-[185px]"
                style={{ animationDelay: `${Math.min(i, 9) * 45}ms` }}
              >
                <AnimeCard item={item} />
              </div>
            ))}
            {loadingMore && (
              <div className="flex w-[150px] shrink-0 items-center justify-center sm:w-[170px]">
                <Loader2 className="h-6 w-6 animate-spin text-iris-300" />
              </div>
            )}
          </div>
          {partialErrors && (
            <p
              className={cx('mt-1 text-[11px] text-mist-500')}
              title={errorSummary(errors)}
            >
              Some sources are unreachable right now: {Object.keys(errors!).join(', ')}
            </p>
          )}
        </>
      )}
    </section>
  )
}

// Self-fetching row for the home page.
export function AnimeRow({
  title,
  section,
  id,
  providers,
}: {
  title: string
  section: string
  id?: string
  providers?: string
}) {
  const state = useCatalogSection(section, providers)
  return <CatalogRow title={title} state={state} id={id} />
}
