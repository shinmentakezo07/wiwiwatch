import { useEffect, useRef, useState } from 'react'
import Hls from 'hls.js'
import { Loader2, Play } from 'lucide-react'
import { api, hlsProxyUrl } from '../lib/api'
import type { Server, StreamSource } from '../lib/types'
import { cx } from '../lib/utils'

type Phase = 'resolving' | 'loading' | 'playing' | 'buffering' | 'paused' | 'ready' | 'embed'

interface PlayerProps {
  provider: string
  server: Server
  episodeKey: string
  serverKey: string
  resumeAt?: number
  onProgress?: (time: number, duration: number) => void
  onEnded?: () => void
  onFail: (reason: string) => void
}

export function Player({
  provider,
  server,
  episodeKey,
  serverKey,
  resumeAt,
  onProgress,
  onEnded,
  onFail,
}: PlayerProps) {
  const videoRef = useRef<HTMLVideoElement>(null)
  const [stream, setStream] = useState<StreamSource | null>(null)
  const [embedUrl, setEmbedUrl] = useState<string | null>(null)
  const [phase, setPhase] = useState<Phase>('resolving')
  const [notice, setNotice] = useState('')

  const resumeAtRef = useRef(resumeAt ?? 0)
  const onProgressRef = useRef(onProgress)
  const onEndedRef = useRef(onEnded)
  const onFailRef = useRef(onFail)

  useEffect(() => {
    resumeAtRef.current = resumeAt ?? 0
  }, [resumeAt])
  useEffect(() => {
    onProgressRef.current = onProgress
    onEndedRef.current = onEnded
    onFailRef.current = onFail
  })

  // Resolve the selected server into a playable source.
  useEffect(() => {
    const ctrl = new AbortController()
    setStream(null)
    setEmbedUrl(null)
    setPhase('resolving')
    setNotice('')
    api
      .stream(provider, server, ctrl.signal)
      .then((src) => {
        if (ctrl.signal.aborted) return
        if (!src.source && src.error) {
          onFailRef.current(src.error)
          return
        }
        if (src.type === 'embed' || !src.source) {
          const url = src.embed || server.url
          if (!url) {
            onFailRef.current('no playable source')
            return
          }
          setEmbedUrl(url)
          setPhase('embed')
          return
        }
        setStream(src)
        setPhase('loading')
      })
      .catch((e: Error) => {
        if (!ctrl.signal.aborted) onFailRef.current(e.message)
      })
    return () => ctrl.abort()
  }, [provider, server.url, serverKey, episodeKey])

  // Attach the resolved stream to the <video> element (hls.js or native).
  useEffect(() => {
    const v = videoRef.current
    if (!stream || !stream.source || !v) return

    let hls: Hls | null = null
    let disposed = false
    let started = false
    let resumeDone = false
    let lastSaved = 0

    const fail = (reason: string) => {
      if (!disposed) onFailRef.current(reason)
    }

    const applyResume = () => {
      const at = resumeAtRef.current
      if (resumeDone || at <= 5) return
      if (Number.isFinite(v.duration) && v.duration > 0) {
        if (at < v.duration - 10) v.currentTime = at
        resumeDone = true
      }
    }

    const tryPlay = () => {
      const p = v.play()
      if (p) {
        p.catch((err: DOMException) => {
          if (disposed) return
          if (err?.name === 'NotAllowedError') setPhase('ready')
          else if (err?.name !== 'AbortError') setNotice(err?.message || err?.name || 'Playback failed')
        })
      }
    }

    const start = () => {
      applyResume()
      if (!started) {
        started = true
        tryPlay()
      }
    }

    const onPlaying = () => setPhase('playing')
    const onWaiting = () => setPhase('buffering')
    const onPause = () => {
      if (!v.ended && v.currentTime > 0) setPhase('paused')
    }
    const onEndedEvent = () => {
      setPhase('paused')
      onEndedRef.current?.()
    }
    const onMeta = () => start()
    const onTime = () => {
      const now = Date.now()
      if (now - lastSaved >= 5000 && v.currentTime > 1) {
        lastSaved = now
        onProgressRef.current?.(v.currentTime, v.duration || 0)
      }
    }
    const onErrorEvent = () => fail('video error')

    v.addEventListener('playing', onPlaying)
    v.addEventListener('waiting', onWaiting)
    v.addEventListener('pause', onPause)
    v.addEventListener('ended', onEndedEvent)
    v.addEventListener('loadedmetadata', onMeta)
    v.addEventListener('timeupdate', onTime)
    v.addEventListener('error', onErrorEvent)

    if (stream.type === 'hls') {
      const url = hlsProxyUrl(stream)
      if (Hls.isSupported()) {
        hls = new Hls({
          maxBufferLength: 30,
          maxMaxBufferLength: 60,
          backBufferLength: 15,
          capLevelToPlayerSize: true,
          enableWorker: true,
        })
        let netRetries = 0
        let mediaRetries = 0
        hls.on(Hls.Events.MANIFEST_PARSED, () => {
          if (!disposed) start()
        })
        hls.on(Hls.Events.ERROR, (_evt, data) => {
          if (disposed || !data.fatal) return
          if (data.type === Hls.ErrorTypes.NETWORK_ERROR && netRetries < 2) {
            netRetries++
            setPhase('buffering')
            hls?.startLoad()
            return
          }
          if (data.type === Hls.ErrorTypes.MEDIA_ERROR && mediaRetries < 2) {
            mediaRetries++
            setPhase('buffering')
            hls?.recoverMediaError()
            return
          }
          hls?.destroy()
          hls = null
          fail(`HLS ${data.details || 'error'}`)
        })
        hls.loadSource(url)
        hls.attachMedia(v)
      } else if (v.canPlayType('application/vnd.apple.mpegurl')) {
        v.src = url
      } else {
        fail('this browser cannot play HLS')
      }
    } else {
      v.src = stream.source
    }

    return () => {
      disposed = true
      v.removeEventListener('playing', onPlaying)
      v.removeEventListener('waiting', onWaiting)
      v.removeEventListener('pause', onPause)
      v.removeEventListener('ended', onEndedEvent)
      v.removeEventListener('loadedmetadata', onMeta)
      v.removeEventListener('timeupdate', onTime)
      v.removeEventListener('error', onErrorEvent)
      if (hls) {
        try {
          hls.stopLoad()
          hls.detachMedia()
          hls.destroy()
        } catch {
          // already torn down
        }
      }
      try {
        v.pause()
        v.removeAttribute('src')
        v.load()
      } catch {
        // ignore teardown errors
      }
    }
  }, [stream])

  const phaseLabel =
    phase === 'embed'
      ? 'Embed player'
      : phase === 'buffering'
        ? 'Buffering…'
        : phase === 'playing'
          ? 'Playing'
          : phase === 'paused'
            ? 'Paused'
            : ''

  return (
    <div className="relative h-full w-full overflow-hidden bg-black">
      {embedUrl ? (
        <iframe
          key={serverKey}
          src={embedUrl}
          title={`${server.name} player`}
          allow="autoplay; fullscreen; encrypted-media; picture-in-picture"
          allowFullScreen
          className="h-full w-full border-0"
        />
      ) : (
        <video
          key={serverKey}
          ref={videoRef}
          controls
          playsInline
          preload="auto"
          className="h-full w-full bg-black"
        >
          {/* hls.js attaches subtitle tracks itself; direct <track> tags are
              only for progressive MP4 and would be blocked cross-origin. */}
          {stream?.type !== 'hls' &&
            stream?.tracks
              ?.filter((t) => t.kind !== 'thumbnails')
              .map((t, i) => (
            <track
              key={`${t.file}-${i}`}
              kind={t.kind || 'captions'}
              label={t.label || ''}
              src={t.file}
              default={t.default}
            />
          ))}
        </video>
      )}

      {(phase === 'resolving' || phase === 'loading') && (
        <div className="absolute inset-0 flex animate-fade-in flex-col items-center justify-center gap-3 bg-ink-950/70 backdrop-blur-sm">
          <Loader2 className="h-8 w-8 animate-spin text-iris-300" />
          <p className="px-6 text-center text-sm text-mist-200">
            {phase === 'resolving' ? `Resolving ${server.name}…` : 'Loading stream…'}
          </p>
        </div>
      )}

      {phase === 'ready' && !embedUrl && (
        <button
          type="button"
          onClick={() => {
            setPhase('loading')
            videoRef.current?.play().catch(() => setPhase('ready'))
          }}
          className="absolute inset-0 flex animate-fade-in flex-col items-center justify-center gap-3 bg-ink-950/55"
        >
          <span className="flex h-16 w-16 animate-pop items-center justify-center rounded-full bg-white text-ink-950 shadow-2xl transition duration-200 ease-settle hover:scale-105 active:scale-95">
            <Play className="h-7 w-7 translate-x-0.5 fill-current" />
          </span>
          <span className="text-sm font-medium text-white">Press to play</span>
        </button>
      )}

      {phaseLabel && (
        <div className="pointer-events-none absolute left-3 top-3 flex animate-fade-in items-center gap-2 rounded-full bg-ink-950/70 px-3 py-1 text-xs font-medium text-mist-200 backdrop-blur">
          <span
            className={cx(
              'h-1.5 w-1.5 rounded-full',
              phase === 'buffering'
                ? 'animate-pulse bg-mist-300'
                : phase === 'playing'
                  ? 'bg-mint-400'
                  : 'bg-mist-400',
            )}
          />
          {phaseLabel}
        </div>
      )}

      {notice && (
        <div className="pointer-events-none absolute bottom-16 left-3 max-w-[80%] animate-fade-in truncate rounded-full bg-ink-950/85 px-3 py-1 text-xs text-mist-200">
          {notice}
        </div>
      )}
    </div>
  )
}
