import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useState,
  type ComponentProps,
} from 'react'
import useEmblaCarousel from 'embla-carousel-react'
import { ChevronLeft, ChevronRight } from 'lucide-react'
import { cx } from '../lib/utils'

type CarouselApi = ReturnType<typeof useEmblaCarousel>[1]
type CarouselOptions = NonNullable<Parameters<typeof useEmblaCarousel>[0]>

interface CarouselContextValue {
  emblaRef: (node: HTMLElement | null) => void
  scrollPrev: () => void
  scrollNext: () => void
  canScrollPrev: boolean
  canScrollNext: boolean
}

const CarouselContext = createContext<CarouselContextValue | null>(null)

function useCarousel(): CarouselContextValue {
  const ctx = useContext(CarouselContext)
  if (!ctx) throw new Error('Carousel parts must be rendered inside <Carousel>')
  return ctx
}

// shadcn-style carousel on Embla: drag/swipe rows with arrows that
// disable themselves at the edges.
export function Carousel({
  opts,
  className,
  children,
  ...props
}: ComponentProps<'div'> & { opts?: CarouselOptions }) {
  const [emblaRef, api] = useEmblaCarousel({
    align: 'start',
    containScroll: 'trimSnaps',
    ...opts,
  })
  const [canScrollPrev, setCanScrollPrev] = useState(false)
  const [canScrollNext, setCanScrollNext] = useState(false)

  const sync = useCallback((embla: CarouselApi) => {
    if (!embla) return
    setCanScrollPrev(embla.canScrollPrev())
    setCanScrollNext(embla.canScrollNext())
  }, [])

  useEffect(() => {
    if (!api) return
    sync(api)
    api.on('select', sync).on('reInit', sync)
    return () => {
      api.off('select', sync).off('reInit', sync)
    }
  }, [api, sync])

  return (
    <CarouselContext.Provider
      value={{
        emblaRef,
        scrollPrev: () => api?.scrollPrev(),
        scrollNext: () => api?.scrollNext(),
        canScrollPrev,
        canScrollNext,
      }}
    >
      <div className={cx('relative', className)} {...props}>
        {children}
      </div>
    </CarouselContext.Provider>
  )
}

export function CarouselContent({
  className,
  viewportClassName,
  ...props
}: ComponentProps<'div'> & { viewportClassName?: string }) {
  const { emblaRef } = useCarousel()
  return (
    <div ref={emblaRef} className={cx('overflow-hidden', viewportClassName)}>
      <div className={cx('flex gap-4', className)} {...props} />
    </div>
  )
}

export function CarouselItem({ className, ...props }: ComponentProps<'div'>) {
  return <div className={cx('shrink-0', className)} {...props} />
}

const arrowStyles =
  'inline-flex items-center justify-center rounded-full text-mist-300 ring-1 ring-white/10 transition duration-200 ease-settle active:scale-[0.97] active:duration-100 hover:bg-white/10 hover:text-white disabled:pointer-events-none disabled:opacity-30'

export function CarouselPrevious({ className, ...props }: ComponentProps<'button'>) {
  const { scrollPrev, canScrollPrev } = useCarousel()
  return (
    <button
      type="button"
      aria-label="Scroll left"
      disabled={!canScrollPrev}
      onClick={scrollPrev}
      className={cx('hidden h-10 w-10 md:inline-flex', arrowStyles, className)}
      {...props}
    >
      <ChevronLeft className="h-4 w-4" />
    </button>
  )
}

export function CarouselNext({ className, ...props }: ComponentProps<'button'>) {
  const { scrollNext, canScrollNext } = useCarousel()
  return (
    <button
      type="button"
      aria-label="Scroll right"
      disabled={!canScrollNext}
      onClick={scrollNext}
      className={cx('hidden h-10 w-10 md:inline-flex', arrowStyles, className)}
      {...props}
    >
      <ChevronRight className="h-4 w-4" />
    </button>
  )
}
