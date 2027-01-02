import { decodeEntities, isHiddenProvider } from './utils'
import { isRecord, toEpisode, toUnifiedResult } from './validate'
import type {
  CatalogPage,
  Episode,
  ProviderInfo,
  Server,
  StreamSource,
  Track,
  UnifiedPage,
  UnifiedResult,
} from './types'

function clean(s: string): string
function clean(s: string | undefined): string | undefined
function clean(s: string | undefined): string | undefined {
  return s ? decodeEntities(s) : s
}

function cleanResult(r: UnifiedResult): UnifiedResult {
  return {
    ...r,
    title: clean(r.title),
    description: clean(r.description),
    providers: Object.fromEntries(
      Object.entries(r.providers).map(([name, p]) => [
        name,
        { ...p, title: clean(p.title), description: clean(p.description) },
      ]),
    ),
  }
}

function toUnifiedPage(raw: Record<string, unknown>): UnifiedPage {
  if (!Array.isArray(raw.results)) throw new Error('Unexpected response from server')
  const results = raw.results
    .map(toUnifiedResult)
    .filter((r): r is UnifiedResult => r !== null)
    .map(cleanResult)
  const page: UnifiedPage = {
    results,
    page: typeof raw.page === 'number' ? raw.page : 1,
    hasMore: Boolean(raw.hasMore),
  }
  if (typeof raw.perPage === 'number') page.perPage = raw.perPage
  if (isRecord(raw.errors)) {
    const entries = Object.entries(raw.errors).filter(
      (entry): entry is [string, string] => typeof entry[1] === 'string',
    )
    if (entries.length > 0) page.errors = Object.fromEntries(entries)
  }
  return page
}

function toProviders(raw: Record<string, unknown>): ProviderInfo[] {
  if (!Array.isArray(raw.providers)) throw new Error('Unexpected response from server')
  return raw.providers.flatMap((p) => {
    if (!isRecord(p) || typeof p.name !== 'string' || isHiddenProvider(p.name)) return []
    const capabilities = Array.isArray(p.capabilities)
      ? p.capabilities.filter((c): c is string => typeof c === 'string')
      : []
    return [{ name: p.name, capabilities }]
  })
}

function toServers(raw: Record<string, unknown>, provider: string, episodeId: string) {
  if (!Array.isArray(raw.servers)) throw new Error('Unexpected response from server')
  const servers: Server[] = []
  for (const s of raw.servers) {
    if (!isRecord(s) || typeof s.type !== 'string' || typeof s.name !== 'string') continue
    if (typeof s.url !== 'string') continue
    const server: Server = { type: s.type, name: s.name, url: s.url }
    if (typeof s.track === 'string') server.track = s.track
    if (isRecord(s.headers)) {
      const headers: Record<string, string> = {}
      for (const [k, v] of Object.entries(s.headers)) {
        if (typeof v === 'string') headers[k] = v
      }
      if (Object.keys(headers).length > 0) server.headers = headers
    }
    servers.push(server)
  }
  return {
    provider: typeof raw.provider === 'string' ? raw.provider : provider,
    episodeId: typeof raw.episodeId === 'string' ? raw.episodeId : episodeId,
    servers,
  }
}

function toStreamSource(raw: Record<string, unknown>): StreamSource {
  if (typeof raw.type !== 'string') throw new Error('Unexpected response from server')
  const out: StreamSource = { type: raw.type }
  if (typeof raw.provider === 'string') out.provider = raw.provider
  if (typeof raw.source === 'string') out.source = raw.source
  if (typeof raw.embed === 'string') out.embed = raw.embed
  if (typeof raw.error === 'string') out.error = raw.error
  if (isRecord(raw.headers)) {
    const headers: Record<string, string> = {}
    for (const [k, v] of Object.entries(raw.headers)) {
      if (typeof v === 'string') headers[k] = v
    }
    if (Object.keys(headers).length > 0) out.headers = headers
  }
  if (isRecord(raw.query)) {
    const query: Record<string, string[]> = {}
    for (const [k, v] of Object.entries(raw.query)) {
      if (typeof v === 'string') query[k] = [v]
      else if (Array.isArray(v)) {
        const vals = v.filter((x): x is string => typeof x === 'string')
        if (vals.length > 0) query[k] = vals
      }
    }
    if (Object.keys(query).length > 0) out.query = query
  }
  if (Array.isArray(raw.tracks)) {
    const tracks = raw.tracks.flatMap((t) => {
      if (!isRecord(t) || typeof t.file !== 'string') return []
      const track: Track = {
        file: t.file,
        label: typeof t.label === 'string' ? t.label : '',
        kind: typeof t.kind === 'string' ? t.kind : '',
      }
      if (typeof t.default === 'boolean') track.default = t.default
      return [track]
    })
    if (tracks.length > 0) out.tracks = tracks
  }
  return out
}

async function getJSON(url: string, signal?: AbortSignal): Promise<Record<string, unknown>> {
  const res = await fetch(url, { signal })
  let data: unknown = null
  try {
    data = await res.json()
  } catch {
    data = null
  }
  const record = isRecord(data) ? data : null
  if (!res.ok) {
    const message = record && typeof record.error === 'string' ? record.error : `HTTP ${res.status}`
    throw new Error(message)
  }
  if (!record) throw new Error('Unexpected response from server')
  return record
}

function query(params: Record<string, string | number | undefined>): string {
  const q = new URLSearchParams()
  for (const [k, v] of Object.entries(params)) {
    if (v !== undefined && v !== '') q.set(k, String(v))
  }
  const s = q.toString()
  return s ? `?${s}` : ''
}

export const api = {
  providers: (signal?: AbortSignal) =>
    getJSON('/api/providers', signal).then(toProviders),

  search: (
    params: { q: string; providers?: string; page?: number; perPage?: number },
    signal?: AbortSignal,
  ) =>
    getJSON(
      `/api/search${query({ q: params.q, providers: params.providers, page: params.page, per_page: params.perPage })}`,
      signal,
    ).then(toUnifiedPage),

  catalog: (
    section: string,
    params: { providers?: string; page?: number; perPage?: number },
    signal?: AbortSignal,
  ) =>
    getJSON(
      `/api/catalog${query({ section, providers: params.providers, page: params.page, per_page: params.perPage })}`,
      signal,
    ).then((raw): CatalogPage => {
      const page = toUnifiedPage(raw)
      return { ...page, section: typeof raw.section === 'string' ? raw.section : section }
    }),

  match: (title: string, opts?: { providers?: string[] }, signal?: AbortSignal) =>
    getJSON(
      `/api/match${query({ title, providers: opts?.providers?.join(',') })}`,
      signal,
    ).then((raw) => {
      const match = toUnifiedResult(raw.match)
      return { match: match ? cleanResult(match) : null }
    }),

  episodes: (
    provider: string,
    animeId: string,
    opts?: { slug?: string; title?: string },
    signal?: AbortSignal,
  ) =>
    getJSON(
      `/api/${encodeURIComponent(provider)}/episodes/${encodeURIComponent(animeId)}${query({ slug: opts?.slug, title: opts?.title })}`,
      signal,
    ).then((raw) => {
      if (!Array.isArray(raw.episodes)) throw new Error('Unexpected response from server')
      const episodes = raw.episodes
        .map(toEpisode)
        .filter((ep): ep is Episode => ep !== null)
        .map((ep) => ({ ...ep, title: clean(ep.title) }))
      return {
        provider: typeof raw.provider === 'string' ? raw.provider : provider,
        animeId: typeof raw.animeId === 'string' ? raw.animeId : animeId,
        episodes,
      }
    }),

  servers: (provider: string, episodeId: string, signal?: AbortSignal) =>
    getJSON(
      `/api/${encodeURIComponent(provider)}/servers/${encodeURIComponent(episodeId)}`,
      signal,
    ).then((raw) => toServers(raw, provider, episodeId)),

  stream: (provider: string, server: Server, signal?: AbortSignal) => {
    const headers = server.headers ?? {}
    return getJSON(
      `/api/${encodeURIComponent(provider)}/stream${query({
        url: server.url,
        referer: headers.Referer || headers.referer,
        origin: headers.Origin || headers.origin,
      })}`,
      signal,
    ).then(toStreamSource)
  },
}

let providersPromise: Promise<ProviderInfo[]> | null = null

// loadProviders shares one /api/providers request across the layout badge and
// the search filter chips instead of fetching it twice on every search visit.
export function loadProviders(): Promise<ProviderInfo[]> {
  if (!providersPromise) {
    providersPromise = api.providers().catch((err: unknown) => {
      providersPromise = null
      throw err
    })
  }
  return providersPromise
}

// hlsProxyUrl routes an HLS source through /api/hls, carrying the CDN's
// required Referer/Origin and any provider-mandated query params.
export function hlsProxyUrl(stream: StreamSource): string {
  const params = new URLSearchParams()
  params.set('url', stream.source ?? '')
  const headers = stream.headers ?? {}
  const ref = headers.Referer || headers.referer
  const org = headers.Origin || headers.origin
  if (ref) params.set('ref', ref)
  if (org) params.set('org', org)
  if (stream.query && Object.keys(stream.query).length > 0) {
    const extra = new URLSearchParams()
    for (const [k, vs] of Object.entries(stream.query)) {
      for (const v of Array.isArray(vs) ? vs : [vs]) extra.append(k, v)
    }
    params.set('q', extra.toString())
  }
  return `/api/hls?${params.toString()}`
}
