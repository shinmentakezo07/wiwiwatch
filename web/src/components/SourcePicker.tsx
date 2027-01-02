import { useEffect } from 'react'
import { loadSource, saveSource, userReady, type CatalogSource } from '../lib/storage'
import { cx } from '../lib/utils'

const OPTIONS: { value: CatalogSource; label: string }[] = [
  { value: '', label: 'All sources' },
  { value: 'anilist', label: 'AniList' },
  { value: 'jikan', label: 'MyAnimeList' },
]

// SourcePicker chooses which metadata source feeds the catalog rows:
// every provider (unified), AniList only, or Jikan (MyAnimeList) only.
// The choice is saved server-side with the rest of the viewer's state.
export function SourcePicker({
  value,
  onChange,
}: {
  value: CatalogSource
  onChange: (source: CatalogSource) => void
}) {
  useEffect(() => {
    // After the first /api/user fetch, re-read the saved preference in case
    // this viewer picked a source in an earlier visit.
    let alive = true
    userReady().then(() => {
      if (alive) onChange(loadSource())
    })
    return () => {
      alive = false
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])

  const pick = (source: CatalogSource) => {
    onChange(source)
    saveSource(source)
  }

  return (
    <div
      role="radiogroup"
      aria-label="Data source"
      className="flex items-center gap-1 rounded-full bg-white/[0.04] p-1 ring-1 ring-white/10"
    >
      {OPTIONS.map((opt) => (
        <button
          key={opt.value}
          type="button"
          role="radio"
          aria-checked={value === opt.value}
          onClick={() => pick(opt.value)}
          className={cx(
            'rounded-full px-3 py-1.5 text-xs font-semibold uppercase tracking-[0.06em] transition duration-200 ease-settle active:scale-[0.97] active:duration-100',
            value === opt.value
              ? 'bg-white text-ink-950 shadow-sm'
              : 'text-mist-400 hover:bg-white/10 hover:text-white',
          )}
        >
          {opt.label}
        </button>
      ))}
    </div>
  )
}
