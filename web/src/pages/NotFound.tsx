import { Link } from 'react-router-dom'
import { Compass, Film, Home as HomeIcon } from 'lucide-react'
import { buttonVariants } from '../components/ui'

export function NotFound() {
  return (
    <div className="relative mx-auto flex min-h-[64vh] w-full max-w-xl flex-col items-center justify-center px-4 text-center">
      <div
        aria-hidden
        className="pointer-events-none absolute top-1/2 left-1/2 h-64 w-64 -translate-x-1/2 -translate-y-1/2 rounded-full bg-white/10 blur-3xl"
      />
      <div className="relative animate-hero-in">
        <p className="font-display text-[7rem] font-extrabold leading-none tracking-tight text-white/[0.08] sm:text-[9rem]">
          404
        </p>
        <span className="absolute left-1/2 top-1/2 flex h-16 w-16 -translate-x-1/2 -translate-y-1/2 animate-pop items-center justify-center rounded-2xl bg-white text-ink-950 shadow-2xl shadow-white/10">
          <Film className="h-7 w-7" />
        </span>
      </div>
      <h1 className="mt-4 animate-fade-up font-display text-2xl font-bold text-white" style={{ animationDelay: '80ms' }}>
        This page wandered off
      </h1>
      <p className="mt-2 max-w-sm animate-fade-up text-sm text-mist-400" style={{ animationDelay: '140ms' }}>
        The link may be old, or the title moved. Head back and keep watching.
      </p>
      <div className="mt-6 flex animate-fade-up gap-3" style={{ animationDelay: '200ms' }}>
        <Link to="/" className={buttonVariants({ variant: 'primary' })}>
          <HomeIcon className="h-4 w-4" />
          Home
        </Link>
        <Link to="/search" className={buttonVariants({ variant: 'secondary' })}>
          <Compass className="h-4 w-4" />
          Browse
        </Link>
      </div>
    </div>
  )
}
