import { flushPromises, mount } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { ref } from 'vue'

import { subscriptionNodeKey } from '@/utils/nodePreferences'

import type { NodeController } from '@/views/HomeView/useNodeController'

import PreProxySelectorModal from '../PreProxySelectorModal.vue'

const mocks = vi.hoisted(() => ({
  edit: vi.fn(),
  restart: vi.fn(),
  reload: vi.fn(),
  select: vi.fn(),
  success: vi.fn(),
  error: vi.fn(),
  resolve: vi.fn(),
}))
const profile = {
  id: 'profile',
  primary_proxy_outbound: 'exit',
  outbounds: [{ id: 'exit', tag: 'Exit', type: 'selector', outbounds: [] }],
}
const selector = {
  name: 'home.nodes.preProxyGroupName',
  type: 'Selector',
  all: ['direct', 'HK', 'HK [Beta]'],
  now: 'HK',
}
const subscriptions = ['Alpha', 'Beta'].map((name) => ({
  id: name,
  name,
  proxies: [{ id: 'same-id', tag: 'HK', type: 'socks' }],
}))

vi.mock('vue-i18n', () => ({
  useI18n: () => ({ t: (key: string) => key, te: () => false }),
}))
vi.mock('@/lang', () => ({ default: { global: { t: (key: string) => key } } }))
vi.mock('@/stores', () => ({
  useKernelApiStore: () => ({
    restartCore: mocks.restart,
    refreshProviderProxies: mocks.reload,
    proxies: { [selector.name]: selector },
    hasNodeCatalog: true,
    getNodePreferenceKey: mocks.resolve,
  }),
  useProfilesStore: () => ({ currentProfile: profile, editProfile: mocks.edit }),
  useSubscribesStore: () => ({ subscribes: subscriptions }),
  useNodeGroupsStore: () => ({ nodeGroups: [] }),
}))
vi.mock('@/utils', () => ({
  APP_TITLE: 'Test',
  deepClone: (v: unknown) => structuredClone(v),
  sampleID: () => 'id',
  message: { success: mocks.success, error: mocks.error },
  handleUseProxy: mocks.select,
}))

const chooseSecond = async () => {
  const controller = {
    activePreProxy: ref({ status: 'none' }),
    primary: ref({ leafName: 'HK' }),
    refresh: vi.fn().mockResolvedValue(undefined),
  } as unknown as NodeController
  const wrapper = mount(PreProxySelectorModal, {
    props: { controller, open: true },
    global: {
      stubs: {
        Modal: { template: '<main><slot/></main>' },
        Input: true,
        Radio: true,
        Select: true,
      },
    },
  })
  const nodes = wrapper.findAll('[data-preproxy-sub-node="HK"]')
  expect(nodes).toHaveLength(2)
  expect(nodes[0]!.text()).toContain('home.nodes.preProxyCurrentExit')
  expect(nodes[1]!.text()).not.toContain('home.nodes.preProxyCurrentExit')
  await nodes[1]!.trigger('click')
  await flushPromises()
}

describe('first pre-proxy selection', () => {
  beforeEach(() => {
    vi.resetAllMocks()
    selector.now = 'HK'
    mocks.resolve.mockImplementation((name: string) => {
      if (name === 'HK') return subscriptionNodeKey('Alpha', 'same-id')
      if (name === 'HK [Beta]') return subscriptionNodeKey('Beta', 'same-id')
      return ''
    })
    mocks.select.mockImplementation(async (group, target) => {
      group.now = target.name
    })
  })

  it('defers automatic apply and selects by subscription and node ID after one restart', async () => {
    await chooseSecond()
    expect(mocks.edit).toHaveBeenCalledExactlyOnceWith(
      'profile',
      expect.objectContaining({
        outbounds: expect.arrayContaining([expect.objectContaining({ tag: selector.name })]),
      }),
      profile,
      { deferApply: true },
    )
    expect(profile.outbounds).toHaveLength(1)
    expect(mocks.restart).toHaveBeenCalledOnce()
    expect(mocks.select).toHaveBeenCalledExactlyOnceWith(
      selector,
      { name: 'HK [Beta]' },
      { refresh: false },
    )
    expect(mocks.reload).toHaveBeenCalledTimes(2)
    expect(mocks.success).toHaveBeenCalledWith('home.nodes.preProxyApplied')
    expect(mocks.error).not.toHaveBeenCalled()
  })

  it('rejects a mismatched controller readback', async () => {
    mocks.select.mockResolvedValueOnce(undefined)
    await chooseSecond()
    expect(mocks.error).toHaveBeenCalledWith('home.nodes.preProxyMismatch')
    expect(mocks.success).not.toHaveBeenCalled()
  })

  it('does not fall back to the other subscription when the requested ID is absent', async () => {
    mocks.resolve.mockImplementation((name: string) =>
      name === 'HK' ? subscriptionNodeKey('Alpha', 'same-id') : '',
    )
    await chooseSecond()
    expect(mocks.select).not.toHaveBeenCalled()
    expect(mocks.success).not.toHaveBeenCalled()
    expect(mocks.error).toHaveBeenCalledWith('home.nodes.preProxyMismatch')
  })
})
