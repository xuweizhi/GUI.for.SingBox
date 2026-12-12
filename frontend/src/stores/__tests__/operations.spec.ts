import { flushPromises } from '@vue/test-utils'
// @vitest-environment jsdom
import { createPinia, setActivePinia } from 'pinia'
import { afterEach, beforeEach, it, expect, vi } from 'vitest'

import { useOperationsStore } from '@/stores/operations'

const { list, cancel, listeners } = vi.hoisted(() => ({
  list: vi.fn(),
  cancel: vi.fn(),
  listeners: new Map<string, () => void>(),
}))
vi.mock('@/bridge/browser/go/bridge/App', () => ({ ListOperations: list, CancelOperation: cancel }))
vi.mock('@/bridge/browser/shared/webui', () => ({
  onRuntimeEvent: (name: string, cb: () => void) => {
    listeners.set(name, cb)
    return () => listeners.delete(name)
  },
}))
const snapshot = (revision: number, instance = 'A') => ({
  instance,
  revision,
  items: [{ id: String(revision), state: 'running' }],
})
beforeEach(() => {
  vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval'] })
  setActivePinia(createPinia())
  list.mockReset()
})
afterEach(() => vi.useRealTimers())
it('reconciles on reconnect, polling and focus, rejects old revisions and resets on a new instance', async () => {
  const store = useOperationsStore()
  list
    .mockResolvedValueOnce(snapshot(3))
    .mockResolvedValueOnce(snapshot(2))
    .mockResolvedValueOnce(snapshot(4))
    .mockResolvedValueOnce(snapshot(1, 'B'))
  const off = store.listen()
  await flushPromises()
  expect(store.active[0]?.id).toBe('3')
  listeners.get('streamConnected')!()
  await flushPromises()
  expect(store.active[0]?.id).toBe('3')
  await vi.advanceTimersByTimeAsync(6000)
  expect(store.active[0]?.id).toBe('4')
  window.dispatchEvent(new Event('focus'))
  await flushPromises()
  expect(store.instance).toBe('B')
  expect(store.active[0]?.id).toBe('1')
  off()
  expect(listeners.size).toBe(0)
  expect(store.items).toEqual([])
})
it('coalesces notifications and ignores late responses after logout', async () => {
  const store = useOperationsStore()
  let response!: (data: ReturnType<typeof snapshot>) => void
  list.mockImplementationOnce(
    () =>
      new Promise((resolve) => {
        response = resolve
      }),
  )
  const stop = store.listen()
  for (let i = 0; i < 5; i++) listeners.get('operationChanged')!()
  expect(list).toHaveBeenCalledTimes(1)
  stop()
  response(snapshot(5))
  await flushPromises()
  expect(store.items).toEqual([])
  expect(list).toHaveBeenCalledTimes(1)
})
