import { useCallback, useMemo, useState } from 'react'
import { Flame } from 'lucide-react'
import { AnimeRow, RowHeading } from '../components/AnimeRow'
import { SourcePicker } from '../components/SourcePicker'
import { ErrorNote } from '../components/ui'
import { loadSource, type CatalogSource } from '../lib/storage'
import { CATALOG_SECTIONS } from '../lib/sections'
import { errorSummary, mergeErrors } from '../lib/utils'

interface RowError {
  error: string | null
  errors?: Record<string, string>
}

// Discover is the hub: one row per catalog section, each linking to its own
// page under /discover/:slug. Fed by the viewer's chosen metadata source.
export function Discover() {
  const [source, setSource] = useState<CatalogSource>(loadSource())
  const [rowErrors, setRowErrors] = useState<Record<string, RowError>>({})
  const providers = source || undefined

  const reportErrors = useCallback(
    (section: string, error: string | null, errors?: Record<string, string>) => {
      setRowErrors((prev) => {
        const existing = prev[section]
        if (existing && existing.error === error && existing.errors === errors) return prev
        if (!error && (!errors || Object.keys(errors).length === 0)) {
          if (!existing) return prev
          const next = { ...prev }
          delete next[section]
          return next
        }
        return { ...prev, [section]: { error, errors } }
      })
    },
    [],
  )

  const { firstError, mergedErrors } = useMemo(() => {
    let first: string | null = null
    const list: Array<Record<string, string> | undefined> = []
    for (const row of Object.values(rowErrors)) {
      if (row.error && !first) first = row.error
      list.push(row.errors)
    }
    return { firstError: first, mergedErrors: mergeErrors(list) }
  }, [rowErrors])

  const hasErrors = Boolean(firstError) || Object.keys(mergedErrors).length > 0

  return (
    <div className="mx-auto w-full max-w-[1440px] space-y-12 px-4 pb-16 pt-10 md:px-8">
      <div className="flex flex-wrap items-end justify-between gap-4">
        <RowHeading title="Discover" as="h1" />
        <SourcePicker value={source} onChange={setSource} />
      </div>

      <p className="-mt-8 flex items-center gap-2 text-sm text-mist-400">
        <Flame className="h-4 w-4 text-coral-400" />
        What everyone is watching right now, and every new episode as it drops.
      </p>

      {hasErrors && (
        <ErrorNote
          message={
            firstError
              ? `Some catalog rows could not load: ${firstError}`
              : `Some sources are unavailable right now — ${errorSummary(mergedErrors)}`
          }
        />
      )}

      {CATALOG_SECTIONS.map((s) => (
        <AnimeRow
          key={s.slug}
          title={s.title}
          section={s.slug}
          id={s.slug}
          providers={providers}
          viewAllTo={'/discover/' + s.slug}
          suppressErrors
          onErrors={reportErrors}
        />
      ))}
    </div>
  )
}
