import {
  CalendarClock,
  Flame,
  Sparkles,
  Star,
  TrendingUp,
  Trophy,
  type LucideIcon,
} from 'lucide-react'

export interface SectionMeta {
  slug: string
  title: string
  blurb: string
  icon: LucideIcon
}

// Catalog sections that get their own page under /discover/:slug.
export const CATALOG_SECTIONS: SectionMeta[] = [
  {
    slug: 'trending',
    title: 'Trending now',
    blurb: 'What everyone is watching right now.',
    icon: Flame,
  },
  {
    slug: 'top',
    title: 'Top rated',
    blurb: 'The highest rated anime of all time.',
    icon: Trophy,
  },
  {
    slug: 'popular',
    title: 'Most popular',
    blurb: 'The all-time crowd favourites.',
    icon: Star,
  },
  {
    slug: 'latest',
    title: 'Latest episodes',
    blurb: 'Every new episode as it drops.',
    icon: TrendingUp,
  },
  {
    slug: 'new',
    title: 'New releases',
    blurb: 'Series that just started airing.',
    icon: Sparkles,
  },
  {
    slug: 'upcoming',
    title: 'Upcoming',
    blurb: 'What is on the horizon.',
    icon: CalendarClock,
  },
]

export function sectionMeta(slug: string | undefined): SectionMeta | undefined {
  return CATALOG_SECTIONS.find((s) => s.slug === slug)
}
