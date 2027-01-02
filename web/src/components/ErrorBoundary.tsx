import { Component, type ReactNode } from 'react'
import { RotateCw } from 'lucide-react'
import { Button } from './ui'

interface Props {
  children: ReactNode
}

interface State {
  error: Error | null
}

// ErrorBoundary catches render-time and lazy-chunk failures so a stale tab
// after a deploy shows a retry UI instead of a blank page.
export class ErrorBoundary extends Component<Props, State> {
  state: State = { error: null }

  static getDerivedStateFromError(error: unknown): State {
    return { error: error instanceof Error ? error : new Error('Something went wrong') }
  }

  render() {
    if (this.state.error) {
      return (
        <div
          role="alert"
          className="mx-auto flex min-h-[50vh] w-full max-w-lg flex-col items-center justify-center gap-4 px-4 py-16 text-center"
        >
          <h1 className="font-display text-2xl font-bold text-white">Something went wrong</h1>
          <p className="max-w-md break-words text-sm text-mist-300">
            {this.state.error.message || 'This page failed to load.'}
          </p>
          <div className="flex flex-wrap items-center justify-center gap-2">
            <Button variant="secondary" onClick={() => window.location.reload()}>
              <RotateCw className="h-3.5 w-3.5" />
              Reload page
            </Button>
            <Button onClick={() => this.setState({ error: null })}>Try again</Button>
          </div>
        </div>
      )
    }
    return this.props.children
  }
}
