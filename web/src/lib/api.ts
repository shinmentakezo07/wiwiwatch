import { decodeEntities } from './utils'
import type {
  CatalogPage,
  EpisodesResponse,
  ProviderInfo,
  Server,
  ServersResponse,
  StreamSource,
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

function cleanUnifiedPage<T extends UnifiedPage>(page: T): T {
  return { ...page, results: page.results.map(cleanResult) }
}

async function getJSON<T>(url: string, signal?: AbortSignal): Promise<T> {
  const res = await fetch(url, { signal })
  const data = (await res.json().catch(() => ({}))) as { error?: string }
  if (!res.ok) throw new Error(data.error || `HTTP ${res.status}`)
  return data as T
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
    getJSON<{ providers: ProviderInfo[] }>('/api/providers', signal).then((r) => r.providers),

  search: (
    params: { q: string; providers?: string; page?: number; perPage?: number },
    signal?: AbortSignal,
  ) =>
    getJSON<UnifiedPage>(
      `/api/search${query({ q: params.q, providers: params.providers, page: params.page, per_page: params.perPage })}`,
      signal,
    ).then(cleanUnifiedPage),

  catalog: (
    section: string,
    params: { providers?: string; page?: number; perPage?: number },
    signal?: AbortSignal,
  ) =>
    getJSON<CatalogPage>(
      `/api/catalog${query({ section, providers: params.providers, page: params.page, per_page: params.perPage })}`,
      signal,
    ).then(cleanUnifiedPage),

  match: (title: string, opts?: { providers?: string[] }, signal?: AbortSignal) =>
    getJSON<{ match: UnifiedResult | null }>(
      `/api/match${query({ title, providers: opts?.providers?.join(',') })}`,
      signal,
    ).then((r) => ({
      match: r.match ? cleanResult(r.match) : null,
    })),

  episodes: (
    provider: string,
    animeId: string,
    opts?: { slug?: string; title?: string },
    signal?: AbortSignal,
  ) =>
    getJSON<EpisodesResponse>(
      `/api/${encodeURIComponent(provider)}/episodes/${encodeURIComponent(animeId)}${query({ slug: opts?.slug, title: opts?.title })}`,
      signal,
    ).then((res) => ({
      ...res,
      episodes: res.episodes.map((ep) => ({ ...ep, title: clean(ep.title) })),
    })),

  servers: (provider: string, episodeId: string, signal?: AbortSignal) =>
    getJSON<ServersResponse>(
      `/api/${encodeURIComponent(provider)}/servers/${encodeURIComponent(episodeId)}`,
      signal,
    ),

  stream: (provider: string, server: Server, signal?: AbortSignal) => {
    const headers = server.headers ?? {}
    return getJSON<StreamSource>(
      `/api/${encodeURIComponent(provider)}/stream${query({
        url: server.url,
        referer: headers.Referer || headers.referer,
        origin: headers.Origin || headers.origin,
      })}`,
      signal,
    )
  },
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
