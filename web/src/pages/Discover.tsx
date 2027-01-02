import { useState } from 'react'
import { Flame } from 'lucide-react'
import { AnimeRow, RowHeading } from '../components/AnimeRow'
import { SourcePicker } from '../components/SourcePicker'
import { loadSource, type CatalogSource } from '../lib/storage'

// Discover is the trending hub: every catalog row in one page, fed by the
// viewer's chosen metadata source (unified, AniList, or MyAnimeList).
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

      <AnimeRow title="Trending now" section="trending" id="trending" providers={providers} />
      <AnimeRow title="Latest episodes" section="latest" id="latest" providers={providers} />
      <AnimeRow title="New releases" section="new" id="new" providers={providers} />
      <AnimeRow title="Most popular" section="popular" id="popular" providers={providers} />
      <AnimeRow title="Upcoming" section="upcoming" id="upcoming" providers={providers} />
      <AnimeRow title="Top rated" section="top" id="top" providers={providers} />
    </div>
  )
}
