import { flushPromises, mount } from '@vue/test-utils'
import { beforeEach, expect, it, vi } from 'vitest'
import { reactive } from 'vue'

const mocks = vi.hoisted(() => ({
  update: vi.fn(),
  reload: vi.fn(),
  targets: vi.fn(),
  submit: vi.fn(),
  kernel: undefined as any,
}))
vi.mock('@/constant/app', () => ({
  DefaultConcurrencyLimit: 8,
  DefaultTestTimeout: 5000,
  DefaultTestURL: 'http://localhost/',
}))
vi.mock('@/stores', () => ({
  useSubscribesStore: () => ({
    getSubscribeById: (id: string) => ({ id, name: id, type: 'Http' }),
    updateSelected: mocks.update,
    reloadFromDisk: mocks.reload,
  }),
  useWebuiAuthStore: () => ({ sessionRevision: 1 }),
  useKernelApiStore: () => mocks.kernel,
  useAppSettingsStore: () => ({
    app: { kernel: { testUrl: 'http://localhost/', testTimeout: 3000, concurrencyLimit: 3 } },
  }),
  useProfilesStore: () => ({ currentProfile: { id: 'profile' } }),
}))
vi.mock('@/bridge/browser/go/bridge/App', () => ({ SubscriptionProbeTargets: mocks.targets }))
vi.mock('@/views/HomeView/nodeLatencyScheduler', () => ({
  nodeLatencyScheduler: { submit: mocks.submit },
}))
vi.mock('vue-i18n', () => ({
  useI18n: () => ({ t: (key: string, args: unknown[] = []) => [key, ...args].join(' ') }),
}))

import SubscriptionBatchPanel from '../SubscriptionBatchPanel.vue'

function mountPanel() {
  return mount(SubscriptionBatchPanel, {
    props: {
      selecting: true,
      visible: [{ id: 'a', type: 'Http' } as App.Subscription],
      modelValue: ['a', 'b'],
      applicationStatus: () => 'pending',
    },
    global: {
      stubs: {
        Select: {
          template: "<button @click=\"$emit('update:modelValue','system')\">proxy</button>",
        },
        Button: { props: ['disabled'], template: '<button :disabled="disabled"><slot/></button>' },
        Modal: { props: ['open'], template: '<div v-if="open"><slot/></div>' },
      },
    },
  })
}
beforeEach(() => {
  vi.resetAllMocks()
  mocks.kernel = reactive({ running: true, pid: 123 })
  mocks.update.mockResolvedValue({
    batchId: 'first',
    changedIds: ['a'],
    items: [
      {
        id: 'a',
        state: 'updated',
        diff: {
          version: 'saved',
          added: ['n'],
          removed: [],
          renamed: [],
          changed: [],
          alsoRenamed: [],
        },
      },
      { id: 'b', state: 'failed', retryable: true, reason: 'request' },
    ],
  })
})

it('freezes the selected scope and retries only failures with the original proxy', async () => {
  const view = mountPanel()
  const click = async (label: string) => {
    await view
      .findAll('button')
      .find((el) => el.text().startsWith(label))!
      .trigger('click')
    await flushPromises()
  }
  expect(view.text()).toContain('batch.selection 2 2 1')
  await click('proxy')
  await click('batch.update')
  expect(mocks.update.mock.calls[0]?.slice(0, 2)).toEqual([['a', 'b'], 'system'])
  await view.setProps({ modelValue: ['other'] })
  await click('batch.retry')
  expect(mocks.reload).toHaveBeenCalledOnce()
  expect(mocks.update.mock.calls[1]?.slice(0, 2)).toEqual([['b'], 'system'])
  view.unmount()
})

it('checks server-mapped runtime names once and cancels when the core changes', async () => {
  const view = mountPanel()
  const cancel = vi.fn()
  mocks.targets.mockResolvedValue({ names: ['one', 'two'], skipped: 0, unavailable: 0 })
  const pending = Promise.withResolvers<unknown>()
  mocks.submit.mockReturnValue({ done: pending.promise, cancel })
  const click = async (label: string) => {
    await view
      .findAll('button')
      .find((el) => el.text() === label)!
      .trigger('click')
    await flushPromises()
  }
  await click('batch.update')
  await click('batch.check')
  expect(mocks.targets).toHaveBeenCalledExactlyOnceWith(123, 'profile', { a: 'saved' })
  expect(mocks.submit).toHaveBeenCalledExactlyOnceWith({
    probeContext: expect.any(Function),
    nodes: ['one', 'two'],
    url: 'http://localhost/',
    timeout: 3000,
    concurrency: 3,
  })
  const context = mocks.submit.mock.calls[0]![0].probeContext
  mocks.kernel.pid = 456
  expect(JSON.parse(context('one'))[0]).toBe(123)
  await flushPromises()
  expect(cancel).toHaveBeenCalledOnce()
  pending.resolve({ success: 2, failure: 0 })
  await flushPromises()
  expect(view.text()).toContain('batch.cancelled')
  expect(view.text()).not.toContain('batch.checkResult')
  view.unmount()
})
