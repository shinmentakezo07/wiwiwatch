export interface ProviderInfo {
  name: string
  capabilities: string[]
}

export interface SearchResult {
  id: string
  title: string
  slug?: string
  url?: string
  image?: string
  format?: string
  status?: string
  year?: number
  episodes?: number
  description?: string
  genres?: string[]
}

export interface UnifiedResult {
  title: string
  normalizedTitle: string
  image?: string
  format?: string
  status?: string
  year?: number
  episodes?: number
  description?: string
  genres?: string[]
  providers: Record<string, SearchResult>
}

export interface UnifiedPage {
  results: UnifiedResult[]
  page: number
  perPage?: number
  hasMore: boolean
  errors?: Record<string, string>
}

export interface CatalogPage extends UnifiedPage {
  section: string
}

export interface ProviderSearchPage {
  provider?: string
  results: SearchResult[]
  page: number
  perPage?: number
  hasMore: boolean
  total?: number
  totalPages?: number
}

export interface Episode {
  number: number
  id: string
  title: string
  url?: string
  /** Optional per-episode thumbnail. Only some providers (e.g. AniList) supply this. */
  image?: string
}

export interface Server {
  type: string
  track?: string
  name: string
  url: string
  headers?: Record<string, string>
}

export interface Track {
  file: string
  label: string
  kind: string
  default?: boolean
}

export interface StreamSource {
  provider?: string
  source?: string
  type: string
  tracks?: Track[]
  embed?: string
  headers?: Record<string, string>
  query?: Record<string, string[]>
  error?: string
}

export interface EpisodesResponse {
  provider: string
  animeId: string
  episodes: Episode[]
}

export interface ServersResponse {
  provider: string
  episodeId: string
  servers: Server[]
}
