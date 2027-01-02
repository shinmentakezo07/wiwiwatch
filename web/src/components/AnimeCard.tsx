import { useState } from 'react'
import { Link } from 'react-router-dom'
import { Film, Play } from 'lucide-react'
import type { UnifiedResult } from '../lib/types'
import { saveAnimeMeta } from '../lib/storage'
import { cx, formatStatus, isDataProvider, orderedProviders, primaryProvider, providerMeta } from '../lib/utils'
import { Badge } from './ui'

export function Poster({
  src,
  alt,
  className,
  title,
  loading = 'lazy',
}: {
  src?: string
  alt: string
  className?: string
  title: string
  loading?: 'lazy' | 'eager'
}) {
  const [failedSrc, setFailedSrc] = useState<string | null>(null)
  const [loadedSrc, setLoadedSrc] = useState<string | null>(null)
  const failed = failedSrc === src
  const loaded = loadedSrc === src
  if (!src || failed) {
    return (
      <div
        className={cx(
          'flex h-full w-full flex-col items-center justify-center gap-2 bg-gradient-to-br from-ink-700 via-ink-800 to-ink-900 p-3 text-center text-mist-400',
          className,
        )}
      >
        <Film className="h-7 w-7 text-iris-400/60" />
        <span className="line-clamp-3 font-display text-xs font-semibold text-mist-300">{title}</span>
      </div>
    )
  }
  return (
    <span className="relative block h-full w-full">
      {!loaded && <span className="skeleton absolute inset-0" aria-hidden />}
      <img
        src={src}
        alt={alt}
        loading={loading}
        ref={(el) => {
          if (el?.complete && el.naturalWidth > 0) setLoadedSrc(src)
        }}
        onLoad={() => setLoadedSrc(src)}
        onError={() => setFailedSrc(src)}
        className={cx(
          'h-full w-full object-cover transition-opacity duration-500',
          loaded ? 'opacity-100' : 'opacity-0',
          className,
        )}
      />
    </span>
  )
}

export function AnimeCard({
  item,
  titleAs = 'h3',
}: {
  item: UnifiedResult
  titleAs?: 'h2' | 'h3'
}) {
  const Heading = titleAs
  const target = primaryProvider(item)
  if (!target) return null
  // Metadata providers are data-only — never list them as watch sources
  // unless they're all a card has (Discover scoped to a metadata source).
  const all = orderedProviders(Object.keys(item.providers))
  const streaming = all.filter((p) => !isDataProvider(p))
  const providers = streaming.length > 0 ? streaming : all

  return (
    <Link
      to={`/anime/${encodeURIComponent(target.provider)}/${encodeURIComponent(target.result.id)}`}
      state={{ item }}
      onClick={() => saveAnimeMeta(target.provider, target.result.id, item)}
      className="group block rounded-2xl outline-none"
    >
      <div className="relative aspect-[2/3] overflow-hidden rounded-2xl bg-ink-800 ring-1 ring-white/10 transition duration-300 ease-settle group-hover:-translate-y-1.5 group-hover:shadow-2xl group-hover:shadow-black group-hover:ring-white/45 group-focus-visible:ring-white">
        <Poster
          src={item.image}
          alt={item.title}
          title={item.title}
          className="grayscale-[0.35] transition duration-500 ease-settle group-hover:scale-[1.06] group-hover:grayscale-0"
        />
        <div className="absolute inset-0 bg-gradient-to-t from-ink-950/90 via-transparent to-ink-950/25 opacity-80 transition duration-300 group-hover:opacity-95" />

        <div className="absolute inset-x-2 top-2 flex items-start justify-between gap-1">
          {item.format ? <Badge>{item.format}</Badge> : <span />}
          {item.episodes ? <Badge>{item.episodes} ep</Badge> : null}
        </div>

        <div className="absolute inset-0 flex items-center justify-center">
          <span className="flex h-12 w-12 scale-75 items-center justify-center rounded-full bg-white text-ink-950 opacity-0 shadow-2xl transition duration-300 ease-settle group-hover:scale-100 group-hover:opacity-100">
            <Play className="h-5 w-5 translate-x-0.5 fill-current" />
          </span>
        </div>

        <div className="absolute inset-x-2 bottom-2 flex items-center gap-1.5 rounded-full bg-ink-950/70 px-2.5 py-1 backdrop-blur">
          {providers.map((p) => (
            <span
              key={p}
              title={providerMeta(p).label}
              className={cx('h-1.5 w-1.5 shrink-0 rounded-full', providerMeta(p).dot)}
            />
          ))}
          <span className="truncate text-[10px] font-medium text-mist-200">
            {providers.map((p) => providerMeta(p).label).join(' · ')}
          </span>
        </div>
      </div>

      <div className="mt-2.5 px-0.5">
        <Heading className="line-clamp-2 font-display text-[15px] font-semibold leading-snug text-mist-100 transition duration-200 ease-settle group-hover:text-white">
          {item.title}
        </Heading>
        <p className="mt-1 flex items-center gap-2 text-xs text-mist-400">
          {item.year ? <span>{item.year}</span> : null}
          {item.year && item.status ? <span className="h-0.5 w-0.5 rounded-full bg-mist-500" /> : null}
          {item.status ? <span>{formatStatus(item.status)}</span> : null}
        </p>
      </div>
    </Link>
  )
}

export function CardSkeleton() {
  return (
    <div className="w-[150px] shrink-0 sm:w-[170px] md:w-[185px]">
      <div className="skeleton aspect-[2/3] rounded-2xl" />
      <div className="skeleton mt-3 h-4 w-4/5 rounded-full" />
      <div className="skeleton mt-2 h-3 w-2/5 rounded-full" />
    </div>
  )
}
