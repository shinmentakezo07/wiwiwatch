import { useEffect, useState } from 'react'
import { Link, NavLink, Outlet, useLocation, useNavigate, useSearchParams } from 'react-router-dom'
import { Compass, Home, Play, Search } from 'lucide-react'
import { api } from '../lib/api'
import type { ProviderInfo } from '../lib/types'
import { cx } from '../lib/utils'

function HeaderSearch() {
  const navigate = useNavigate()
  const location = useLocation()
  const [params] = useSearchParams()
  const urlQuery = location.pathname === '/search' ? (params.get('q') ?? '') : ''
  const [value, setValue] = useState(urlQuery)

  useEffect(() => {
    setValue(urlQuery)
  }, [urlQuery])

  const submit = (e: React.FormEvent) => {
    e.preventDefault()
    const q = value.trim()
    navigate(q ? `/search?q=${encodeURIComponent(q)}` : '/search')
  }

  return (
    <form onSubmit={submit} role="search" className="relative min-w-0 flex-1 sm:max-w-sm lg:max-w-md">
      <Search className="pointer-events-none absolute left-3.5 top-1/2 h-4 w-4 -translate-y-1/2 text-mist-400" />
      <input
        type="search"
        value={value}
        onChange={(e) => setValue(e.target.value)}
        placeholder="Search anime across every source"
        aria-label="Search anime"
        className="h-10 w-full rounded-full bg-white/[0.06] pl-10 pr-4 text-sm text-mist-100 outline-none ring-1 ring-white/10 transition placeholder:text-mist-500 hover:bg-white/[0.09] focus:bg-white/[0.09] focus:ring-iris-400/60"
      />
    </form>
  )
}

function navClass({ isActive }: { isActive: boolean }) {
  return cx(
    'inline-flex items-center gap-1.5 rounded-full px-3 py-1.5 text-sm font-medium transition',
    isActive ? 'bg-white/10 text-white' : 'text-mist-300 hover:bg-white/[0.06] hover:text-white',
  )
}

export function Layout() {
  const [providers, setProviders] = useState<ProviderInfo[]>([])
  const { pathname } = useLocation()

  useEffect(() => {
    const ctrl = new AbortController()
    api
      .providers(ctrl.signal)
      .then(setProviders)
      .catch(() => {
        // Header badge is informational; ignore failures.
      })
    return () => ctrl.abort()
  }, [])

  useEffect(() => {
    window.scrollTo({ top: 0, behavior: 'auto' })
  }, [pathname])

  return (
    <div className="flex min-h-dvh flex-col">
      <div aria-hidden className="pointer-events-none fixed inset-0 -z-10 overflow-hidden">
        <div className="absolute -top-48 left-1/2 h-[520px] w-[860px] -translate-x-1/2 rounded-full bg-iris-600/15 blur-[130px]" />
        <div className="absolute bottom-0 right-0 h-[380px] w-[540px] rounded-full bg-coral-500/10 blur-[140px]" />
      </div>

      <header className="sticky top-0 z-50 border-b border-white/5 bg-ink-950/75 backdrop-blur-xl">
        <div className="mx-auto flex h-16 w-full max-w-[1440px] items-center gap-3 px-4 md:gap-5 md:px-8">
          <Link
            to="/"
            className="flex shrink-0 items-center gap-2.5 rounded-full outline-none focus-visible:ring-2 focus-visible:ring-iris-400"
            aria-label="kaze home"
          >
            <span className="flex h-8 w-8 items-center justify-center rounded-xl bg-gradient-to-br from-iris-500 to-coral-500 text-white shadow-lg shadow-iris-500/30">
              <Play className="h-4 w-4 translate-x-0.5 fill-current" />
            </span>
            <span className="font-display text-[22px] font-extrabold leading-none tracking-tight text-white">
              kaze
            </span>
          </Link>

          <nav className="hidden items-center gap-1 md:flex" aria-label="Primary">
            <NavLink to="/" end className={navClass}>
              <Home className="h-4 w-4" />
              Home
            </NavLink>
            <NavLink to="/search" className={navClass}>
              <Compass className="h-4 w-4" />
              Browse
            </NavLink>
          </nav>

          <div className="ml-auto flex min-w-0 flex-1 justify-end sm:flex-none">
            <HeaderSearch />
          </div>

          {providers.length > 0 && (
            <span
              className="hidden shrink-0 items-center gap-1.5 rounded-full bg-white/[0.06] px-3 py-1.5 text-xs font-medium text-mist-300 ring-1 ring-white/10 lg:inline-flex"
              title={`Sources: ${providers.map((p) => p.name).join(', ')}`}
            >
              <span className="relative flex h-1.5 w-1.5">
                <span className="absolute inline-flex h-full w-full animate-ping rounded-full bg-mint-400 opacity-60" />
                <span className="relative inline-flex h-1.5 w-1.5 rounded-full bg-mint-400" />
              </span>
              {providers.length} sources
            </span>
          )}
        </div>
      </header>

      <main className="flex-1">
        <Outlet />
      </main>

      <footer className="border-t border-white/5">
        <div className="mx-auto flex w-full max-w-[1440px] flex-col gap-1 px-4 py-6 text-xs text-mist-500 sm:flex-row sm:items-center sm:justify-between md:px-8">
          <p>
            <span className="font-display font-bold text-mist-300">kaze</span> — one gateway,
            every source.
          </p>
          <p>HLS playback is proxied through the gateway; embeds play in an iframe.</p>
        </div>
      </footer>
    </div>
  )
}
