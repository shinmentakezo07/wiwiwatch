import { useEffect, useRef, useState } from 'react'
import { Link, NavLink, Outlet, useLocation, useNavigate, useSearchParams } from 'react-router-dom'
import { Compass, Flame, Home, Play, Search } from 'lucide-react'
import { loadProviders } from '../lib/api'
import type { ProviderInfo } from '../lib/types'
import { cx } from '../lib/utils'

const PRIMARY_LINKS = [
  { to: '/', label: 'Home', icon: Home, end: true },
  { to: '/discover', label: 'Discover', icon: Flame, end: false },
  { to: '/search', label: 'Browse', icon: Compass, end: false },
]

function HeaderSearch() {
  const navigate = useNavigate()
  const location = useLocation()
  const [params] = useSearchParams()
  const urlQuery = location.pathname === '/search' ? (params.get('q') ?? '') : ''
  const [value, setValue] = useState(urlQuery)
  const inputRef = useRef<HTMLInputElement>(null)

  useEffect(() => {
    setValue(urlQuery)
  }, [urlQuery])

  // Press "/" anywhere (outside a field) to jump straight to search.
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key !== '/' || e.metaKey || e.ctrlKey || e.altKey) return
      const el = e.target as HTMLElement | null
      const tag = el?.tagName
      if (tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT' || el?.isContentEditable) return
      e.preventDefault()
      inputRef.current?.focus()
      inputRef.current?.select()
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [])

  const submit = (e: React.FormEvent) => {
    e.preventDefault()
    const q = value.trim()
    navigate(q ? `/search?q=${encodeURIComponent(q)}` : '/search')
    inputRef.current?.blur()
  }

  return (
    <form onSubmit={submit} role="search" className="group relative min-w-0 flex-1 sm:max-w-sm lg:max-w-md">
      <Search className="pointer-events-none absolute left-3.5 top-1/2 h-4 w-4 -translate-y-1/2 text-mist-400 transition-colors duration-200 group-focus-within:text-iris-300" />
      <input
        ref={inputRef}
        type="search"
        value={value}
        onChange={(e) => setValue(e.target.value)}
        placeholder="Search anime across every source"
        aria-label="Search anime"
        className="peer h-10 w-full rounded-full bg-white/[0.06] pl-10 pr-10 text-sm text-mist-100 outline-none ring-1 ring-white/10 transition duration-200 ease-settle placeholder:text-mist-500 hover:bg-white/[0.09] focus:bg-white/[0.09] focus:ring-iris-400/60 sm:pr-12"
      />
      <kbd
        aria-hidden
        className="pointer-events-none absolute right-3 top-1/2 hidden -translate-y-1/2 rounded-md bg-white/[0.07] px-1.5 py-0.5 font-sans text-[10px] font-semibold text-mist-500 ring-1 ring-white/10 transition-opacity duration-200 peer-focus:opacity-0 sm:block"
      >
        /
      </kbd>
    </form>
  )
}

function navClass({ isActive }: { isActive: boolean }) {
  return cx(
    'group relative inline-flex items-center gap-1.5 rounded-full px-3 py-1.5 text-sm font-medium transition duration-200 ease-settle',
    isActive
      ? 'bg-white text-ink-950 shadow-sm shadow-white/10'
      : 'text-mist-300 hover:bg-white/[0.06] hover:text-white',
  )
}

export function Layout() {
  const [providers, setProviders] = useState<ProviderInfo[]>([])
  const [scrolled, setScrolled] = useState(false)
  const { pathname } = useLocation()
  const mainRef = useRef<HTMLElement>(null)
  const firstPathRef = useRef(true)

  useEffect(() => {
    let alive = true
    loadProviders()
      .then((list) => {
        if (alive) setProviders(list)
      })
      .catch(() => {
        // Header badge is informational; ignore failures.
      })
    return () => {
      alive = false
    }
  }, [])

  useEffect(() => {
    window.scrollTo({ top: 0, behavior: 'auto' })
  }, [pathname])

  useEffect(() => {
    if (firstPathRef.current) {
      firstPathRef.current = false
      return
    }
    const frame = requestAnimationFrame(() => {
      const main = mainRef.current
      if (!main) return
      const heading = main.querySelector('h1')
      if (heading instanceof HTMLElement && !heading.hasAttribute('tabindex')) {
        heading.setAttribute('tabindex', '-1')
      }
      const target = heading instanceof HTMLElement ? heading : main
      target.focus({ preventScroll: true })
    })
    return () => cancelAnimationFrame(frame)
  }, [pathname])

  useEffect(() => {
    const onScroll = () => setScrolled(window.scrollY > 12)
    onScroll()
    window.addEventListener('scroll', onScroll, { passive: true })
    return () => window.removeEventListener('scroll', onScroll)
  }, [])

  return (
    <div className="flex min-h-dvh flex-col pb-16 md:pb-0">
      <a
        href="#main-content"
        className="sr-only focus:not-sr-only focus:fixed focus:left-4 focus:top-4 focus:z-[60] focus:rounded-full focus:bg-white focus:px-4 focus:py-2 focus:text-sm focus:font-semibold focus:text-ink-950"
      >
        Skip to content
      </a>
      <div aria-hidden className="pointer-events-none fixed inset-0 -z-10 overflow-hidden">
        <div className="absolute -top-48 left-1/2 h-[520px] w-[860px] -translate-x-1/2 rounded-full bg-white/[0.04] blur-[130px]" />
        <div className="absolute bottom-0 right-0 h-[380px] w-[540px] rounded-full bg-white/[0.03] blur-[140px]" />
      </div>

      <header
        className={cx(
          'sticky top-0 z-50 border-b backdrop-blur-xl transition duration-300 ease-settle',
          scrolled
            ? 'border-white/10 bg-ink-950/85 shadow-lg shadow-ink-950/40'
            : 'border-white/5 bg-ink-950/60',
        )}
      >
        <div className="mx-auto flex h-16 w-full max-w-[1440px] items-center gap-3 px-4 md:gap-5 md:px-8">
          <Link
            to="/"
            className="group flex shrink-0 items-center gap-2.5 rounded-full outline-none focus-visible:ring-2 focus-visible:ring-iris-400"
            aria-label="kaze home"
          >
            <span className="flex h-8 w-8 items-center justify-center rounded-xl bg-white text-ink-950 shadow-lg shadow-white/10 transition duration-300 ease-settle group-hover:-rotate-6 group-hover:scale-105">
              <Play className="h-4 w-4 translate-x-0.5 fill-current" />
            </span>
            <span className="font-display text-[22px] font-extrabold leading-none tracking-tight text-white">
              kaze
            </span>
          </Link>

          <nav className="hidden items-center gap-1 md:flex" aria-label="Primary">
            <NavLink to="/" end className={navClass}>
              {({ isActive }) => (
                <>
                  <Home className="h-4 w-4" />
                  Home
                  <span
                    className={cx(
                      'absolute inset-x-3 -bottom-px h-0.5 rounded-full bg-gradient-to-r from-iris-400 to-coral-400 transition duration-300 ease-settle',
                      isActive ? 'scale-x-100 opacity-100' : 'scale-x-0 opacity-0',
                    )}
                  />
                </>
              )}
            </NavLink>
            <NavLink to="/discover" className={navClass}>
              {({ isActive }) => (
                <>
                  <Flame className="h-4 w-4" />
                  Discover
                  <span
                    className={cx(
                      'absolute inset-x-3 -bottom-px h-0.5 rounded-full bg-gradient-to-r from-iris-400 to-coral-400 transition duration-300 ease-settle',
                      isActive ? 'scale-x-100 opacity-100' : 'scale-x-0 opacity-0',
                    )}
                  />
                </>
              )}
            </NavLink>
            <NavLink to="/search" className={navClass}>
              {({ isActive }) => (
                <>
                  <Compass className="h-4 w-4" />
                  Browse
                  <span
                    className={cx(
                      'absolute inset-x-3 -bottom-px h-0.5 rounded-full bg-gradient-to-r from-iris-400 to-coral-400 transition duration-300 ease-settle',
                      isActive ? 'scale-x-100 opacity-100' : 'scale-x-0 opacity-0',
                    )}
                  />
                </>
              )}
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

      <main id="main-content" ref={mainRef} tabIndex={-1} className="flex-1 outline-none">
        <Outlet />
      </main>

      <nav
        aria-label="Primary mobile"
        className="fixed inset-x-0 bottom-0 z-50 border-t border-white/10 bg-ink-950/90 backdrop-blur-xl md:hidden"
      >
        <div className="mx-auto flex max-w-md items-stretch justify-around px-2 pb-[env(safe-area-inset-bottom)]">
          {PRIMARY_LINKS.map(({ to, label, icon: Icon, end }) => (
            <NavLink
              key={to}
              to={to}
              end={end}
              className={({ isActive }) =>
                cx(
                  'flex min-h-14 flex-1 flex-col items-center justify-center gap-1 rounded-xl px-2 py-2 text-[11px] font-medium transition duration-200 ease-settle',
                  isActive ? 'text-white' : 'text-mist-400 hover:text-white',
                )
              }
            >
              <Icon className="h-5 w-5" />
              {label}
            </NavLink>
          ))}
        </div>
      </nav>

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
