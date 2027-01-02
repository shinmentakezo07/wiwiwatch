import { lazy, Suspense } from 'react'
import { Route, Routes } from 'react-router-dom'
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

export default function App() {
  return (
    <Routes>
      <Route element={<Layout />}>
        <Route index element={<Home />} />
        <Route
          path="search"
          element={
            <Suspense fallback={<PageFallback />}>
              <SearchPage />
            </Suspense>
          }
        />
        <Route
          path="discover"
          element={
            <Suspense fallback={<PageFallback />}>
              <Discover />
            </Suspense>
          }
        />
        <Route
          path="discover/:slug"
          element={
            <Suspense fallback={<PageFallback />}>
              <Section />
            </Suspense>
          }
        />
        <Route
          path="anime/:provider/:id"
          element={
            <Suspense fallback={<PageFallback />}>
              <AnimeDetail />
            </Suspense>
          }
        />
        <Route
          path="watch/:provider/:animeId/:episodeId"
          element={
            <Suspense fallback={<PageFallback />}>
              <Watch />
            </Suspense>
          }
        />
        <Route
          path="*"
          element={
            <Suspense fallback={<PageFallback />}>
              <NotFound />
            </Suspense>
          }
        />
      </Route>
    </Routes>
  )
}
