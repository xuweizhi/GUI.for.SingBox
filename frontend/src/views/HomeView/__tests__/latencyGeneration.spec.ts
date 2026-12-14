import { it, expect, vi } from 'vitest'
import { effectScope, nextTick, reactive } from 'vue'
const m = vi.hoisted(() => ({ request: vi.fn(), getRuntime: () => ({}) as any }))
vi.mock('@/api/kernel', () => ({ getProxyDelay: m.request }))
vi.mock('@/bridge', () => ({}))
vi.mock('@/utils/helper', () => ({ handleUseProxy: vi.fn() }))
vi.mock('@/stores', () => ({
  useAppSettingsStore: () => ({
    app: {
      nodePreferences: { favorites: [], recent: [] },
      kernel: { testUrl: 'https://test.invalid/', testTimeout: 5000, concurrencyLimit: 2 },
    },
  }),
  useProfilesStore: () => ({ currentProfile: { id: 'p', outbounds: [], route: { final: '' } } }),
  useSubscribesStore: () => ({ subscribes: [] }),
  useNodeGroupsStore: () => ({ nodeGroups: [] }),
  useKernelApiStore: () => m.getRuntime(),
}))
import { useNodeController } from '@/views/HomeView/useNodeController'
it('does not reuse a pending latency request from an old core for the same label', async () => {
  const runtime = reactive({
    pid: 100,
    running: true,
    config: { mode: 'rule' },
    proxies: { N: { name: 'N', type: 'Socks', history: [] as Array<{ delay: number }> } },
    refreshProviderProxies: async () => {},
  })
  m.getRuntime = () => runtime
  const first = Promise.withResolvers<{ delay: number }>()
  m.request.mockImplementationOnce(() => first.promise).mockResolvedValue({ delay: 7 })
  const scope = effectScope()
  const controller = scope.run(useNodeController)!
  try {
    const measuring = controller.testNode('N')
    await nextTick()
    expect(m.request).toHaveBeenCalledTimes(1)
    runtime.pid = 200
    runtime.proxies.N = { name: 'N', type: 'Socks', history: [] }
    await nextTick()
    expect((await measuring).ok).toBe(false)
    const again = controller.testNode('N')
    await nextTick()
    first.resolve({ delay: 999 })
    expect((await again).ok).toBe(true)
    expect(runtime.proxies.N.history.at(-1)?.delay).toBe(7)
    expect(m.request).toHaveBeenCalledTimes(2)
  } finally {
    first.resolve({ delay: 999 })
    scope.stop()
  }
})
