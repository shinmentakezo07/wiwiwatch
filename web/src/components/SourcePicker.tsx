import { useEffect, useRef } from 'react'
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
  const buttonsRef = useRef<Array<HTMLButtonElement | null>>([])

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
  }, [onChange])

  const pick = (source: CatalogSource) => {
    onChange(source)
    saveSource(source)
  }

  const selectedIndex = Math.max(
    0,
    OPTIONS.findIndex((opt) => opt.value === value),
  )

  const onKeyDown = (e: React.KeyboardEvent<HTMLDivElement>) => {
    let next = selectedIndex
    switch (e.key) {
      case 'ArrowRight':
      case 'ArrowDown':
        next = (selectedIndex + 1) % OPTIONS.length
        break
      case 'ArrowLeft':
      case 'ArrowUp':
        next = (selectedIndex - 1 + OPTIONS.length) % OPTIONS.length
        break
      case 'Home':
        next = 0
        break
      case 'End':
        next = OPTIONS.length - 1
        break
      default:
        return
    }
    e.preventDefault()
    pick(OPTIONS[next].value)
    buttonsRef.current[next]?.focus()
  }

  return (
    <div
      role="radiogroup"
      aria-label="Data source"
      onKeyDown={onKeyDown}
      className="flex items-center gap-1 rounded-full bg-white/[0.04] p-1 ring-1 ring-white/10"
    >
      {OPTIONS.map((opt, index) => {
        const checked = value === opt.value
        return (
          <button
            key={opt.value}
            ref={(el) => {
              buttonsRef.current[index] = el
            }}
            type="button"
            role="radio"
            aria-checked={checked}
            tabIndex={checked ? 0 : -1}
            onClick={() => pick(opt.value)}
            className={cx(
              'rounded-full px-3 py-1.5 text-xs font-semibold uppercase tracking-[0.06em] transition duration-200 ease-settle active:scale-[0.97] active:duration-100',
              checked
                ? 'bg-white text-ink-950 shadow-sm'
                : 'text-mist-400 hover:bg-white/10 hover:text-white',
            )}
          >
            {opt.label}
          </button>
        )
      })}
    </div>
  )
}
