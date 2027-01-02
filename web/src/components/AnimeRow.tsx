import { useEffect } from 'react'
import { Link } from 'react-router-dom'
import { ArrowRight, Loader2 } from 'lucide-react'
import type { CatalogState } from '../lib/useCatalog'
import { useCatalogSection } from '../lib/useCatalog'
import { cx, errorSummary, isRetryableError } from '../lib/utils'
import { AnimeCard, CardSkeleton } from './AnimeCard'
import { Button, ErrorNote } from './ui'
import {
  Carousel,
  CarouselContent,
  CarouselItem,
  CarouselNext,
  CarouselPrevious,
} from './carousel'

export function RowHeading({
  title,
  action,
  as: Heading = 'h2',
}: {
  title: string
  action?: React.ReactNode
  as?: 'h1' | 'h2'
}) {
  return (
    <div className="mb-4 flex items-end justify-between gap-4">
      <div className="flex items-center gap-3">
        <span className="h-5 w-1 rounded-full bg-iris-400" />
        <Heading className="font-display text-xl font-bold uppercase tracking-[0.08em] text-white sm:text-2xl">
          {title}
        </Heading>
      </div>
      {action}
    </div>
  )
}

export function CatalogRow({
  title,
  state,
  id,
  viewAllTo,
  suppressErrors,
}: {
  title: string
  state: CatalogState
  id?: string
  viewAllTo?: string
  suppressErrors?: boolean
}) {
  const { items, loading, loadingMore, hasMore, errors, error, loadMore, reload } = state

  const allFailed = !loading && items.length === 0 && !!errors && Object.keys(errors).length > 0
  const partialErrors = items.length > 0 && errors && Object.keys(errors).length > 0

  if (suppressErrors && (error || allFailed)) return null

  const retryable = !errors || Object.values(errors).some(isRetryableError)

  return (
    <section id={id} className="scroll-mt-24">
      <RowHeading
        title={title}
        action={
          <div className="flex items-center gap-1.5">
            {viewAllTo && (
              <Link
                to={viewAllTo}
                className="inline-flex items-center gap-1 rounded-full px-3 py-1.5 text-xs font-medium text-mist-300 transition hover:bg-white/[0.06] hover:text-white"
              >
                View all
                <ArrowRight className="h-3.5 w-3.5" />
              </Link>
            )}
            {hasMore && (
              <Button size="sm" variant="ghost" onClick={loadMore} loading={loadingMore}>
                {loadingMore ? 'Loading' : 'Load more'}
              </Button>
            )}
          </div>
        }
      />

      {error ? (
        <ErrorNote
          message={`Could not load ${title.toLowerCase()}: ${error}`}
          onRetry={isRetryableError(error) ? reload : undefined}
        />
      ) : allFailed ? (
        <ErrorNote
          message={`Providers failed — ${errorSummary(errors)}`}
          onRetry={retryable ? reload : undefined}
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
          <Carousel>
            <CarouselContent viewportClassName="-mx-4 px-4 pb-2 md:-mx-8 md:px-8">
              {items.map((item, i) => (
                <CarouselItem
                  key={item.normalizedTitle || item.title}
                  className="w-[150px] animate-fade-up sm:w-[170px] md:w-[185px]"
                  style={{ animationDelay: `${Math.min(i, 9) * 45}ms` }}
                >
                  <AnimeCard item={item} />
                </CarouselItem>
              ))}
              {loadingMore && (
                <CarouselItem className="flex w-[150px] items-center justify-center sm:w-[170px]">
                  <Loader2 className="h-6 w-6 animate-spin text-iris-300" />
                </CarouselItem>
              )}
            </CarouselContent>
            <CarouselPrevious className="absolute -left-2 top-1/2 z-10 -translate-y-1/2" />
            <CarouselNext className="absolute -right-2 top-1/2 z-10 -translate-y-1/2" />
          </Carousel>
          {partialErrors && !suppressErrors && (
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
  viewAllTo,
  suppressErrors,
  onErrors,
}: {
  title: string
  section: string
  id?: string
  providers?: string
  viewAllTo?: string
  suppressErrors?: boolean
  onErrors?: (
    section: string,
    error: string | null,
    errors: Record<string, string> | undefined,
  ) => void
}) {
  const state = useCatalogSection(section, providers)
  const { error, errors } = state
  useEffect(() => {
    onErrors?.(section, error, errors)
  }, [section, error, errors, onErrors])
  return (
    <CatalogRow
      title={title}
      state={state}
      id={id}
      viewAllTo={viewAllTo}
      suppressErrors={suppressErrors}
    />
  )
}
