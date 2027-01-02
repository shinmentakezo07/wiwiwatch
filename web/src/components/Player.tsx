import { useEffect, useRef, useState } from 'react'
import Hls from 'hls.js'
import { Loader2, Play } from 'lucide-react'
import { api, hlsProxyUrl } from '../lib/api'
import type { Server, StreamSource } from '../lib/types'

type Phase = 'resolving' | 'loading' | 'playing' | 'buffering' | 'paused' | 'ready' | 'embed'

function isHttpUrl(raw: string): boolean {
  try {
    const u = new URL(raw)
    return u.protocol === 'http:' || u.protocol === 'https:'
  } catch {
    return false
  }
}

interface PlayerProps {
  provider: string
  server: Server
  episodeKey: string
  serverKey: string
  resumeAt?: number
  poster?: string
  onProgress?: (time: number, duration: number) => void
  onEnded?: () => void
  onFail: (reason: string) => void
  onPlay?: () => void
  onPlayingChange?: (playing: boolean) => void
}

export function Player({
  provider,
  server,
  episodeKey,
  serverKey,
  resumeAt,
  poster,
  onProgress,
  onEnded,
  onFail,
  onPlay,
  onPlayingChange,
}: PlayerProps) {
  const videoRef = useRef<HTMLVideoElement>(null)
  const [stream, setStream] = useState<StreamSource | null>(null)
  const [embedUrl, setEmbedUrl] = useState<string | null>(null)
  const [phase, setPhase] = useState<Phase>('resolving')
  const [notice, setNotice] = useState('')

  const resumeAtRef = useRef(resumeAt ?? 0)
  const applyResumeRef = useRef<(() => void) | null>(null)
  const onProgressRef = useRef(onProgress)
  const onEndedRef = useRef(onEnded)
  const onFailRef = useRef(onFail)
  const onPlayRef = useRef(onPlay)
  const onPlayingChangeRef = useRef(onPlayingChange)

  useEffect(() => {
    resumeAtRef.current = resumeAt ?? 0
    if ((resumeAt ?? 0) > 5) applyResumeRef.current?.()
  }, [resumeAt])
  useEffect(() => {
    onProgressRef.current = onProgress
    onEndedRef.current = onEnded
    onFailRef.current = onFail
    onPlayRef.current = onPlay
    onPlayingChangeRef.current = onPlayingChange
  })

  // Resolve the selected server into a playable source.
  useEffect(() => {
    const ctrl = new AbortController()
    setStream(null)
    setEmbedUrl(null)
    setPhase('resolving')
    setNotice('')
    onPlayingChangeRef.current?.(false)
    api
      .stream(provider, server, ctrl.signal)
      .then((src) => {
        if (ctrl.signal.aborted) return
        if (src.type === 'error') {
          onFailRef.current(src.error || 'no playable source')
          return
        }
        if (src.type === 'embed' || !src.source) {
          const url = src.embed || server.url
          if (!url || !isHttpUrl(url)) {
            onFailRef.current(src.error || 'no playable source')
            return
          }
          // A resolver failure still leaves a valid embed URL: play the
          // iframe and surface the resolver error as a notice instead of
          // failing the whole server.
          if (src.error) setNotice(src.error)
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
    // Capture the callback for this stream so a teardown after navigating to
    // another episode still reports the old episode's final position.
    const report = onProgressRef.current

    const fail = (reason: string) => {
      if (!disposed) onFailRef.current(reason)
    }

    const applyResume = () => {
      if (resumeDone) return
      const at = resumeAtRef.current
      if (at <= 5) return
      if (!Number.isFinite(v.duration) || v.duration <= 0) return
      if (v.currentTime > 1) {
        resumeDone = true
        return
      }
      if (at < v.duration - 10) v.currentTime = at
      resumeDone = true
    }
    applyResumeRef.current = applyResume

    const reportProgress = (time: number, duration: number) => {
      if (!Number.isFinite(time) || time <= 1) return
      const dur = Number.isFinite(duration) && duration > 0 ? duration : 0
      lastSaved = Date.now()
      report?.(time, dur)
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

    const onPlaying = () => {
      setPhase('playing')
      onPlayRef.current?.()
      onPlayingChangeRef.current?.(true)
    }
    const onWaiting = () => setPhase('buffering')
    const onPause = () => {
      if (!v.ended && v.currentTime > 0) {
        setPhase('paused')
        onPlayingChangeRef.current?.(false)
        reportProgress(v.currentTime, v.duration)
      }
    }
    const onEndedEvent = () => {
      setPhase('paused')
      onPlayingChangeRef.current?.(false)
      const end = Number.isFinite(v.duration) && v.duration > 0 ? v.duration : v.currentTime
      reportProgress(end, end)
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
      if (applyResumeRef.current === applyResume) applyResumeRef.current = null
      reportProgress(v.currentTime, v.duration)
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
          poster={poster}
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
        <div className="absolute inset-0 z-10 flex animate-fade-in flex-col items-center justify-center gap-4 overflow-hidden bg-ink-950/80 backdrop-blur-sm">
          {poster && (
            <img
              src={poster}
              alt=""
              aria-hidden
              className="absolute inset-0 h-full w-full scale-110 object-cover opacity-25 blur-2xl"
            />
          )}
          <div
            aria-hidden
            className="absolute inset-0 bg-gradient-to-b from-ink-950/70 via-ink-950/40 to-ink-950/90"
          />
          <div className="relative flex h-11 w-11 items-center justify-center sm:h-14 sm:w-14">
            <span aria-hidden className="absolute inset-0 rounded-full border-2 border-white/10" />
            <span
              aria-hidden
              className="absolute inset-0 animate-spin rounded-full border-2 border-transparent border-t-iris-300"
            />
            <Play className="h-4 w-4 translate-x-0.5 fill-mist-200 text-mist-200 sm:h-5 sm:w-5" />
          </div>
          <div className="relative px-6 text-center">
            <p className="text-sm font-medium text-mist-100">
              {phase === 'resolving' ? `Resolving ${server.name}…` : 'Loading stream…'}
            </p>
            <p className="mt-1 hidden text-[11px] text-mist-400 sm:block">
              {phase === 'resolving'
                ? 'Finding a playable source for this episode'
                : 'Buffering the first frames'}
            </p>
          </div>
        </div>
      )}

      {phase === 'ready' && !embedUrl && (
        <button
          type="button"
          onClick={() => {
            setPhase('loading')
            videoRef.current?.play().catch(() => setPhase('ready'))
          }}
          className="group absolute inset-0 z-10 flex animate-fade-in flex-col items-center justify-center gap-3 overflow-hidden bg-ink-950/60 sm:gap-4"
        >
          {poster && (
            <img
              src={poster}
              alt=""
              aria-hidden
              className="absolute inset-0 h-full w-full object-cover opacity-45"
            />
          )}
          <span
            aria-hidden
            className="absolute inset-0 bg-gradient-to-t from-ink-950/90 via-ink-950/25 to-ink-950/60"
          />
          <span className="relative flex h-16 w-16 items-center justify-center sm:h-20 sm:w-20">
            <span
              aria-hidden
              className="absolute inset-0 rounded-full bg-white/10 ring-1 ring-white/20 transition duration-300 ease-settle group-hover:scale-110"
            />
            <span className="relative flex h-12 w-12 items-center justify-center rounded-full bg-white text-ink-950 shadow-2xl shadow-black/50 transition duration-200 ease-settle group-hover:scale-105 group-active:scale-95 sm:h-16 sm:w-16">
              <Play className="h-5 w-5 translate-x-0.5 fill-current sm:h-7 sm:w-7" />
            </span>
          </span>
          <span className="relative text-center">
            <span className="block font-display text-base font-bold text-white">
              Ready — press play
            </span>
            <span className="mt-0.5 hidden text-xs text-mist-300 sm:block">
              Your browser paused autoplay — start when you're ready
            </span>
          </span>
        </button>
      )}

      {phaseLabel && (
        <div className="pointer-events-none absolute left-3 top-3 z-20 flex animate-fade-in items-center gap-2 rounded-full bg-ink-950/70 px-3 py-1.5 text-xs font-medium text-mist-100 ring-1 ring-white/10 backdrop-blur-md">
          {phase === 'playing' ? (
            <span className="flex h-3 w-3 items-end justify-center gap-[2px]" aria-hidden>
              {[0, 1, 2].map((i) => (
                <span
                  key={i}
                  className="h-full w-[2px] origin-bottom animate-eq rounded-full bg-mint-400"
                  style={{ animationDelay: `${i * 140}ms` }}
                />
              ))}
            </span>
          ) : phase === 'buffering' ? (
            <Loader2 className="h-3 w-3 animate-spin text-iris-300" />
          ) : (
            <span className="h-1.5 w-1.5 rounded-full bg-mist-400" />
          )}
          {phaseLabel}
        </div>
      )}

      {notice && (
        <div className="pointer-events-none absolute bottom-16 left-3 z-20 max-w-[80%] animate-fade-in truncate rounded-full bg-ink-950/85 px-3 py-1.5 text-xs text-mist-200 ring-1 ring-white/10 backdrop-blur">
          {notice}
        </div>
      )}
    </div>
  )
}
