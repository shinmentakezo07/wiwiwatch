import { useState } from 'react'
import { Flame } from 'lucide-react'
import { AnimeRow, RowHeading } from '../components/AnimeRow'
import { SourcePicker } from '../components/SourcePicker'
import { loadSource, type CatalogSource } from '../lib/storage'
import { CATALOG_SECTIONS } from '../lib/sections'

// Discover is the hub: one row per catalog section, each linking to its own
// page under /discover/:slug. Fed by the viewer's chosen metadata source.
export function Discover() {
  const [source, setSource] = useState<CatalogSource>(loadSource())
  const providers = source || undefined

  return (
    <div className="mx-auto w-full max-w-[1440px] space-y-12 px-4 pb-16 pt-10 md:px-8">
      <div className="flex flex-wrap items-end justify-between gap-4">
        <RowHeading title="Discover" />
        <SourcePicker value={source} onChange={setSource} />
      </div>

      <p className="-mt-8 flex items-center gap-2 text-sm text-mist-400">
        <Flame className="h-4 w-4 text-coral-400" />
        What everyone is watching right now, and every new episode as it drops.
      </p>

      {CATALOG_SECTIONS.map((s) => (
        <AnimeRow
          key={s.slug}
          title={s.title}
          section={s.slug}
          id={s.slug}
          providers={providers}
          viewAllTo={'/discover/' + s.slug}
        />
      ))}
    </div>
  )
}
