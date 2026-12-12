import type { StatisticsBucket, StatisticsQuery } from '@/types/statistics'

export const ranges = ['today', 'day', 'week', 'month'] as const
export type Range = (typeof ranges)[number]
export function statisticsRange(range: Range, now = new Date()): StatisticsQuery {
  const end = (Math.floor(now.getTime() / 60000) + 1) * 60
  const midnight = new Date(now)
  midnight.setHours(0, 0, 0, 0)
  const start =
    range === 'today'
      ? midnight.getTime() / 1000
      : end - 86400 * (range === 'month' ? 30 : range === 'week' ? 7 : 1)
  return {
    start,
    end,
    step: range === 'month' ? 3600 : range === 'week' || end - start > 1500 * 60 ? 900 : 60,
  }
}
export function trafficPath(
  points: StatisticsBucket[],
  field: 'upload' | 'download',
  peak: number,
) {
  const parts: string[] = []
  let gap = true
  points.forEach((p, i) => {
    if (!p.seconds) {
      gap = true
      return
    }
    const x = ((1000 * i) / Math.max(1, points.length - 1)).toFixed(2)
    const y = (196 - (190 * p[field]) / Math.max(1, peak)).toFixed(2)
    parts.push((gap ? 'M' : 'L') + x + ' ' + y + (gap ? 'h0.1' : ''))
    gap = false
  })
  return parts.join(' ')
}
