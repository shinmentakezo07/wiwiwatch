import { useState } from 'react'
import { Link, useParams } from 'react-router-dom'
import { ArrowLeft, Loader2 } from 'lucide-react'
import { AnimeCard, CardSkeleton } from '../components/AnimeCard'
import { RowHeading } from '../components/AnimeRow'
import { SourcePicker } from '../components/SourcePicker'
import { ErrorNote, Button } from '../components/ui'
import { loadSource, type CatalogSource } from '../lib/storage'
import { useCatalogSection } from '../lib/useCatalog'
import { errorSummary, isRetryableError } from '../lib/utils'
import { sectionMeta } from '../lib/sections'

// A single catalog section as its own page: full grid, load more, and the
// viewer's metadata source picker. /discover links here per section.
export function Section() {
  const { slug } = useParams()
  const meta = sectionMeta(slug)
  const [source, setSource] = useState<CatalogSource>(loadSource())
  const providers = source || undefined
  const { items, loading, loadingMore, hasMore, errors, error, loadMore, reload } =
    useCatalogSection(meta?.slug ?? '', providers)

  if (!meta) {
    return (
      <div className="mx-auto w-full max-w-[1440px] px-4 pb-16 pt-10 md:px-8">
        <RowHeading title="Unknown section" as="h1" />
        <p className="text-sm text-mist-400">
          That catalog section does not exist.{' '}
          <Link to="/discover" className="text-iris-300 underline underline-offset-2 hover:text-white">
            Back to Discover
          </Link>
        </p>
      </div>
    )
  }

  const Icon = meta.icon
  const allFailed = !loading && items.length === 0 && !!errors && Object.keys(errors).length > 0

  return (
    <div className="mx-auto w-full max-w-[1440px] px-4 pb-16 pt-10 md:px-8">
      <div className="mb-8 flex flex-wrap items-end justify-between gap-4">
        <div>
          <Link
            to="/discover"
            className="mb-3 inline-flex items-center gap-1.5 text-xs font-medium text-mist-400 transition hover:text-white"
          >
            <ArrowLeft className="h-3.5 w-3.5" />
            Discover
          </Link>
          <div className="flex items-center gap-3">
            <span className="h-5 w-1 rounded-full bg-iris-400" />
            <h1 className="font-display text-2xl font-bold uppercase tracking-[0.08em] text-white sm:text-3xl">
              {meta.title}
            </h1>
          </div>
          <p className="mt-2 flex items-center gap-2 text-sm text-mist-400">
            <Icon className="h-4 w-4 text-coral-400" />
            {meta.blurb}
          </p>
        </div>
        <SourcePicker value={source} onChange={setSource} />
      </div>

      {error ? (
        <ErrorNote
          message={`Could not load ${meta.title.toLowerCase()}: ${error}`}
          onRetry={isRetryableError(error) ? reload : undefined}
        />
      ) : allFailed ? (
        <ErrorNote
          message={`Providers failed — ${errorSummary(errors)}`}
          onRetry={errors && Object.values(errors).some(isRetryableError) ? reload : undefined}
        />
      ) : (
        <>
          <div className="grid grid-cols-3 gap-4 sm:grid-cols-4 md:grid-cols-5 lg:grid-cols-6 xl:grid-cols-7">
            {loading
              ? Array.from({ length: 12 }).map((_, i) => <CardSkeleton key={i} />)
              : items.map((item, i) => (
                  <div
                    key={item.normalizedTitle || item.title}
                    className="animate-fade-up"
                    style={{ animationDelay: `${Math.min(i, 11) * 35}ms` }}
                  >
                    <AnimeCard item={item} titleAs="h2" />
                  </div>
                ))}
            {loadingMore &&
              Array.from({ length: 6 }).map((_, i) => (
                <div key={`more-${i}`} className="flex items-center justify-center py-6">
                  <Loader2 className="h-6 w-6 animate-spin text-iris-300" />
                </div>
              ))}
          </div>
          {!loading && items.length === 0 && (
            <p className="rounded-2xl bg-white/[0.03] px-4 py-6 text-sm text-mist-400 ring-1 ring-white/5">
              Nothing in this section right now.
            </p>
          )}
          {hasMore && (
            <div className="mt-8 flex justify-center">
              <Button onClick={loadMore} loading={loadingMore}>
                {loadingMore ? 'Loading' : 'Load more'}
              </Button>
            </div>
          )}
          {items.length > 0 && errors && Object.keys(errors).length > 0 && (
            <p className="mt-4 text-center text-[11px] text-mist-500" title={errorSummary(errors)}>
              Some sources are unreachable right now: {Object.keys(errors).join(', ')}
            </p>
          )}
        </>
      )}
    </div>
  )
}
