import { lazy, Suspense, type ReactNode } from 'react'
import { Route, Routes } from 'react-router-dom'
import { ErrorBoundary } from './components/ErrorBoundary'
import { Layout } from './components/Layout'
import { Home } from './pages/Home'
import { Spinner } from './components/ui'

// Watch pulls in hls.js, so keep it out of the home/search bundle.
const SearchPage = lazy(() => import('./pages/Search').then((m) => ({ default: m.SearchPage })))
const Discover = lazy(() => import('./pages/Discover').then((m) => ({ default: m.Discover })))
const Section = lazy(() => import('./pages/Section').then((m) => ({ default: m.Section })))
const AnimeDetail = lazy(() =>
  import('./pages/AnimeDetail').then((m) => ({ default: m.AnimeDetail })),
)
const Watch = lazy(() => import('./pages/Watch').then((m) => ({ default: m.Watch })))
const NotFound = lazy(() => import('./pages/NotFound').then((m) => ({ default: m.NotFound })))

function PageFallback() {
  return (
    <div className="flex min-h-[50vh] items-center justify-center">
      <Spinner className="h-7 w-7" />
    </div>
  )
}

function RouteBoundary({ children }: { children: ReactNode }) {
  return (
    <ErrorBoundary>
      <Suspense fallback={<PageFallback />}>{children}</Suspense>
    </ErrorBoundary>
  )
}

export default function App() {
  return (
    <Routes>
      <Route element={<Layout />}>
        <Route
          index
          element={
            <RouteBoundary>
              <Home />
            </RouteBoundary>
          }
        />
        <Route
          path="search"
          element={
            <RouteBoundary>
              <SearchPage />
            </RouteBoundary>
          }
        />
        <Route
          path="discover"
          element={
            <RouteBoundary>
              <Discover />
            </RouteBoundary>
          }
        />
        <Route
          path="discover/:slug"
          element={
            <RouteBoundary>
              <Section />
            </RouteBoundary>
          }
        />
        <Route
          path="anime/:provider/:id"
          element={
            <RouteBoundary>
              <AnimeDetail />
            </RouteBoundary>
          }
        />
        <Route
          path="watch/:provider/:animeId/:episodeId"
          element={
            <RouteBoundary>
              <Watch />
            </RouteBoundary>
          }
        />
        <Route
          path="*"
          element={
            <RouteBoundary>
              <NotFound />
            </RouteBoundary>
          }
        />
      </Route>
    </Routes>
  )
}
