import { mount, flushPromises } from '@vue/test-utils'
import { it, expect, vi } from 'vitest'
import { reactive } from 'vue'

import Panel from '../NodeProbePanel.vue'
const old = {
  kind: 'nodeProbe',
  id: 'old',
  state: 'succeeded',
  finishedAt: Date.now(),
  revision: 1,
}
const fresh = { kind: 'nodeProbe', id: 'new', state: 'running', cancellable: true, revision: 2 }
const ops = reactive({
  items: [old] as (typeof old | typeof fresh)[],
  instance: 's1',
  cancel: vi.fn(),
  refresh: async () => {
    ops.items = [fresh, old]
  },
})
vi.mock('@/stores/operations', () => ({ useOperationsStore: () => ops }))
const replace = vi.fn().mockResolvedValue(undefined)
vi.mock('vue-router', () => ({
  useRouter: () => ({ replace }),
  useRoute: () => ({ query: { operation: 'old' } }),
}))
vi.mock('vue-i18n', () => ({ useI18n: () => ({ t: (key: string) => key }) }))
vi.mock('@/utils', () => ({ confirm: async () => {}, sampleID: () => 'req', formatBytes: String }))
vi.mock('@/bridge/browser/go/bridge/App', () => ({
  GetProbeOptions: async () => ({ runtimeRevision: 'v', targets: [{ id: 't', connect: 'abc' }] }),
  StartNodeProbe: async () => 'new',
  GetNodeProbeResult: async (id: string) => ({
    target: id,
    metrics: [],
    chain: ['a'],
    checkedAt: Date.now(),
  }),
}))
it('running another probe after opening old operation', async () => {
  const vm = mount(Panel, {
    props: { names: ['a'] },
    global: { stubs: { Button: { template: '<button><slot/></button>' }, Select: true } },
  })
  await flushPromises()
  expect(vm.text()).toContain('service.succeeded')
  await vm
    .findAll('button')
    .find((b) => b.text() === 'probe.start')!
    .trigger('click')
  await flushPromises()
  expect(replace).toHaveBeenCalledWith({ query: { operation: 'new' } })
  ops.items = [fresh, old]
  await flushPromises()
  expect(vm.find('[role=status]').text()).toContain('service.running')
  await vm
    .findAll('button')
    .find((b) => b.text() === 'common.cancel')!
    .trigger('click')
  expect(ops.cancel).toHaveBeenCalledWith('new')
  vm.unmount()
})
