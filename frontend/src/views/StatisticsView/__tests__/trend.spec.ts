import { it, expect } from 'vitest'

import type { StatisticsBucket } from '@/types/statistics'

import { statisticsRange, trafficPath } from '../trend'

it('uses browser midnight and minute aligned half-open windows', () => {
  const now = new Date(2026, 4, 3, 0, 0, 51)
  const today = statisticsRange('today', now)
  expect(today.start * 1000).toBe(new Date(2026, 4, 3).getTime())
  expect(today.end - today.start).toBe(60)
  for (const range of ['day', 'week', 'month'] as const) {
    const q = statisticsRange(range, now)
    expect((q.end - q.start) / q.step).toBe({ day: 1440, week: 672, month: 720 }[range])
  }
})
it('breaks lines across unavailable measurements while retaining real zeroes', () => {
  const points = [10, 10, 0, 10].map((seconds) => ({ seconds, upload: 0 }) as StatisticsBucket)
  const path = trafficPath(points, 'upload', 0)
  expect(path.match(/M/g)).toHaveLength(2)
  expect(path.match(/L/g)).toHaveLength(1)
  expect(path).not.toContain('NaN')
})
