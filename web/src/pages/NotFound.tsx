import { Link } from 'react-router-dom'
import { Compass, Home as HomeIcon } from 'lucide-react'
import { buttonVariants } from '../components/ui'

export function NotFound() {
  return (
    <div className="mx-auto flex min-h-[60vh] w-full max-w-xl flex-col items-center justify-center px-4 text-center">
      <p className="font-display text-6xl font-extrabold text-white/10">404</p>
      <h1 className="mt-2 font-display text-2xl font-bold text-white">This page wandered off</h1>
      <p className="mt-2 text-sm text-mist-400">
        The link may be old, or the title moved. Head back and keep watching.
      </p>
      <div className="mt-6 flex gap-3">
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
