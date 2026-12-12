import { flushPromises, mount } from '@vue/test-utils'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'

import { GetStatisticsStatus, SetStatisticsOptions } from '@/bridge'

import type { StatisticsStatus } from '@/types/statistics'

import StatisticsView from '../index.vue'

vi.mock('@/bridge', () => ({
  GetStatisticsStatus: vi.fn(),
  QueryStatistics: vi.fn().mockResolvedValue({ total: {}, rules: {}, exits: {} }),
  SetStatisticsOptions: vi.fn(),
  ClearStatistics: vi.fn(),
}))
vi.mock('@/utils/format', () => ({ formatBytes: String }))
vi.mock('@/utils', () => ({ confirm: vi.fn() }))
vi.mock('vue-i18n', () => ({ useI18n: () => ({ t: (key: string) => key, te: () => false }) }))

const original: StatisticsStatus = {
  options: { enabled: true, details: true, days: 7, limitMiB: 128 },
  state: 'collecting',
  version: 'v1',
  last: 0,
  oldest: 0,
  bytes: 0,
}
const disabled: StatisticsStatus = {
  ...original,
  options: { ...original.options, enabled: false },
  state: 'off',
  version: 'v2',
}
beforeEach(() => {
  vi.useFakeTimers()
  vi.clearAllMocks()
  vi.mocked(GetStatisticsStatus).mockResolvedValueOnce(original).mockResolvedValue(disabled)
})
afterEach(() => vi.useRealTimers())

it.each(['poll', 'save'])('protects a stale retention draft on %s', async (event) => {
  const w = mount(StatisticsView, {
    global: {
      stubs: {
        Card: { template: '<section><slot/></section>' },
        Button: { template: '<button><slot/></button>' },
      },
    },
  })
  try {
    await flushPromises()
    await w.get('select').setValue('30')
    const save = w.get('.settings button')
    if (event === 'poll') {
      await vi.advanceTimersByTimeAsync(60000)
      expect(SetStatisticsOptions).not.toHaveBeenCalled()
    } else {
      vi.mocked(SetStatisticsOptions).mockRejectedValueOnce(new Error('settings changed'))
      await save.trigger('click')
      await flushPromises()
      expect(SetStatisticsOptions).toHaveBeenCalledWith({ ...original.options, days: 30 }, 'v1')
    }
    expect(save.attributes('disabled')).toBeDefined()
    expect(w.get('[role="alert"]').text()).toContain('statistics.conflict')
    await w.get('[role="alert"] button').trigger('click')
    expect(w.get('select').element.value).toBe('7')
    expect(w.get<HTMLInputElement>('input[type="checkbox"]').element.checked).toBe(false)
    expect(w.find('[role="alert"]').exists()).toBe(false)
  } finally {
    w.unmount()
  }
})
