// @vitest-environment jsdom
import { flushPromises, shallowMount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { reactive } from 'vue'

import { useOperationsStore } from '@/stores/operations'

import OperationsDrawer from '@/components/_common/OperationsDrawer.vue'

const { list, listeners, reload, apply, sync } = vi.hoisted(() => ({
  list: vi.fn(),
  listeners: new Map<string, () => void>(),
  reload: vi.fn(),
  apply: vi.fn(),
  sync: vi.fn(),
}))
vi.mock('@/bridge/browser/go/bridge/App', () => ({
  ListOperations: list,
  CancelOperation: vi.fn(),
}))
vi.mock('@/bridge/browser/shared/webui', () => ({
  onRuntimeEvent: (name: string, cb: () => void) => {
    listeners.set(name, cb)
    return () => listeners.delete(name)
  },
}))
vi.mock('@/components/_common/SubscriptionResult.vue', () => ({
  default: { template: '<span />' },
}))
const kernel = reactive({
  restarting: false,
  syncSubscriptionApplication: apply,
  syncManagedCore: sync,
})
vi.mock('@/stores', () => ({
  useKernelApiStore: () => kernel,
  useSubscribesStore: () => ({ reloadFromDisk: reload }),
}))
vi.mock('vue-i18n', () => ({ useI18n: () => ({ t: (key: string) => key }) }))
vi.mock('vue-router', () => ({ useRouter: () => ({ push: vi.fn() }) }))
const saved = {
  id: 'one',
  revision: 2,
  finishedAt: 1000,
  kind: 'subscriptionWorkflow',
  state: 'succeeded',
  summary: { commit: 'saved', application: { state: 'pending', reason: 'saveOnly' } },
}
const failed = {
  id: 'two',
  revision: 4,
  finishedAt: 2000,
  kind: 'subscriptionWorkflow',
  state: 'failed',
  summary: { commit: 'none', code: 'allFailed' },
}
const snapshot = (revision: number, items: unknown[]) => ({ instance: 'A', revision, items })
describe('drawer reconciliation on reconnect', () => {
  const mount = () =>
    shallowMount(OperationsDrawer, { global: { stubs: { Modal: true, Button: true } } })
  beforeEach(() => {
    kernel.restarting = false
    setActivePinia(createPinia())
    list.mockReset().mockResolvedValueOnce(snapshot(1, []))
    reload.mockReset().mockResolvedValue(['alpha'])
    apply.mockReset().mockResolvedValue(undefined)
    sync.mockReset().mockResolvedValue(undefined)
  })
  afterEach(() => vi.restoreAllMocks())
  it.each([false, true])(
    'refreshes saved metadata even if a later job failed (%s)',
    async (hasLaterJob) => {
      const wrapper = mount()
      try {
        await flushPromises()
        expect(reload).not.toHaveBeenCalled()
        const next = snapshot(4, hasLaterJob ? [failed, saved] : [saved])
        list.mockResolvedValue(next)
        listeners.get('streamConnected')!()
        await flushPromises()
        expect(useOperationsStore().workflows).toHaveLength(next.items.length)
        expect(reload).toHaveBeenCalledTimes(1)
        expect(apply).toHaveBeenCalledWith(saved.summary.application, ['alpha'])
        listeners.get('operationChanged')!()
        await flushPromises()
        expect(reload).toHaveBeenCalledTimes(1)
      } finally {
        wrapper.unmount()
      }
    },
  )
  it('compares installed versions once for coalesced saves, including a later no-op', async () => {
    const wrapper = mount()
    try {
      await flushPromises()
      const latest = {
        ...saved,
        id: 'new',
        revision: 5,
        summary: { commit: 'saved', application: { state: 'unchanged' } },
      }
      list.mockResolvedValue(snapshot(6, [saved, failed, latest]))
      listeners.get('streamConnected')!()
      await flushPromises()
      expect(reload).toHaveBeenCalledTimes(1)
      expect(sync).toHaveBeenCalledExactlyOnceWith(true)
      expect(apply).not.toHaveBeenCalled()
      listeners.get('operationChanged')!()
      await flushPromises()
      expect(reload).toHaveBeenCalledTimes(1)
    } finally {
      wrapper.unmount()
    }
  })
  it('retries a failed read on refresh and accepts a lower revision from a new service', async () => {
    const wrapper = mount()
    try {
      await flushPromises()
      reload.mockRejectedValueOnce(new Error('temporary'))
      list.mockResolvedValue(snapshot(4, [saved, failed]))
      listeners.get('operationChanged')!()
      await flushPromises()
      expect(apply).not.toHaveBeenCalled()
      listeners.get('streamConnected')!()
      await flushPromises()
      expect(apply).toHaveBeenCalledTimes(1)
      list.mockResolvedValue({ ...snapshot(1, [{ ...saved, revision: 1 }]), instance: 'B' })
      listeners.get('streamConnected')!()
      await flushPromises()
      expect(reload).toHaveBeenCalledTimes(3)
      expect(sync).toHaveBeenCalledExactlyOnceWith(true)
    } finally {
      wrapper.unmount()
    }
  })
  it('rechecks the installed versions after a service restart even without history', async () => {
    const wrapper = mount()
    try {
      await flushPromises()
      list.mockResolvedValue({ ...snapshot(0, []), instance: 'B' })
      listeners.get('streamConnected')!()
      await flushPromises()
      listeners.get('streamConnected')!()
      await flushPromises()
      expect(reload).toHaveBeenCalledOnce()
      expect(sync).toHaveBeenCalledExactlyOnceWith(true)
    } finally {
      wrapper.unmount()
    }
  })
  it('waits for an active core transition before acknowledging a save', async () => {
    const wrapper = mount()
    try {
      await flushPromises()
      kernel.restarting = true
      list.mockResolvedValue(snapshot(2, [saved]))
      listeners.get('operationChanged')!()
      await flushPromises()
      expect(reload).not.toHaveBeenCalled()
      kernel.restarting = false
      await flushPromises()
      expect(reload).toHaveBeenCalledOnce()
      expect(apply).toHaveBeenCalledWith(saved.summary.application, ['alpha'])
    } finally {
      wrapper.unmount()
    }
  })
  it('compares all installed versions when another save supersedes a read', async () => {
    const wrapper = mount()
    try {
      await flushPromises()
      let release!: (ids: string[]) => void
      reload.mockReturnValueOnce(
        new Promise<string[]>((resolve) => {
          release = resolve
        }),
      )
      list
        .mockResolvedValueOnce(snapshot(2, [saved]))
        .mockResolvedValueOnce(snapshot(4, [saved, { ...saved, id: 'two', revision: 4 }]))
      listeners.get('operationChanged')!()
      await flushPromises()
      listeners.get('operationChanged')!()
      await flushPromises()
      expect(reload.mock.calls[0]![0].isCurrent()).toBe(false)
      release(['alpha'])
      await flushPromises()
      expect(apply).not.toHaveBeenCalled()
      expect(reload).toHaveBeenCalledTimes(2)
      expect(sync).toHaveBeenCalledExactlyOnceWith(true)
    } finally {
      wrapper.unmount()
    }
  })
  it('drops in-flight publications when the drawer session ends', async () => {
    const wrapper = mount()
    await flushPromises()
    let done!: (ids: string[]) => void
    reload.mockReturnValueOnce(
      new Promise<string[]>((r) => {
        done = r
      }),
    )
    list.mockResolvedValue(snapshot(2, [saved]))
    listeners.get('operationChanged')!()
    await flushPromises()
    wrapper.unmount()
    done(['alpha'])
    await flushPromises()
    expect(apply).not.toHaveBeenCalled()
    expect(sync).not.toHaveBeenCalled()
    expect(reload.mock.calls[0]![0].isCurrent()).toBe(false)
  })
  it('retains the pending indication when an unrelated failure arrives during reload', async () => {
    const wrapper = mount()
    try {
      await flushPromises()
      let resolve!: (ids: string[]) => void
      const wait = new Promise<string[]>((r) => {
        resolve = r
      })
      reload.mockReturnValueOnce(wait)
      list
        .mockResolvedValueOnce(snapshot(2, [saved]))
        .mockResolvedValueOnce(snapshot(4, [failed, saved]))
      listeners.get('operationChanged')!()
      await flushPromises()
      expect(reload).toHaveBeenCalledTimes(1)
      listeners.get('operationChanged')!()
      await flushPromises()
      resolve(['alpha'])
      await flushPromises()
      expect(apply).toHaveBeenCalledWith(saved.summary.application, ['alpha'])
    } finally {
      wrapper.unmount()
    }
  })
})
