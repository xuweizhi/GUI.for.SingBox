import { createPinia, setActivePinia } from 'pinia'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { nextTick } from 'vue'

const mocks = vi.hoisted(() => ({
  autoStart: false,
  autoRestart: false,
  handlers: new Map<string, (value: any) => void>(),
  groups: [] as App.NodeGroup[],
  sources: [] as App.Subscription[],
  plugins: [] as { disabled: boolean; triggers: string[] }[],
  apply: vi.fn(),
  discard: vi.fn().mockResolvedValue(undefined),
  check: vi.fn(),
  start: vi.fn(),
  probe: vi.fn(),
  generate: vi.fn(),
  replace: vi.fn(),
  stoppedHook: vi.fn().mockResolvedValue(undefined),
  remove: vi.fn(),
  beforeStart: vi.fn(),
  profile: {} as App.Profile,
  restored: {} as App.Profile,
}))

vi.mock('@/api/kernel', () => ({
  getProxies: vi.fn().mockResolvedValue({ proxies: {} }),
  getConfigs: vi.fn().mockResolvedValue({ mode: 'rule' }),
  setConfigs: vi.fn(),
  onLogs: vi.fn(),
  onMemory: vi.fn(),
  onConnections: vi.fn(),
  onTraffic: vi.fn(),
  initWebsocket: vi.fn(),
  destroyWebsocket: vi.fn(),
  probeApiAvailability: mocks.probe,
}))
vi.mock('@/utils/selectionReview', () => ({
  reviewSelections: vi.fn().mockResolvedValue(undefined),
}))
vi.mock('@/bridge', () => ({
  DiscardSelectionPreview: mocks.discard,
  CoreApplySnapshot: vi.fn().mockResolvedValue({ pid: 123 }),
  ApplyCoreCandidate: mocks.apply,
  ReadCoreLog: vi.fn().mockResolvedValue(''),
  StopOwnedCore: vi.fn().mockResolvedValue(undefined),
  Exec: mocks.check,
  ExecBackground: mocks.start,
  AbsolutePath: vi.fn(async (path: string) => `/workspace/${path}`),
  FileExists: vi.fn(),
  MoveFile: vi.fn(),
  ReadFile: vi.fn().mockResolvedValue('{}'),
  RemoveFile: mocks.remove,
  WriteFile: vi.fn().mockResolvedValue(undefined),
  FindOwnedCore: vi.fn().mockResolvedValue(123),
}))
vi.mock('@/constant/profile', () => ({ DefaultInboundMixed: vi.fn() }))
vi.mock('@/stores', () => ({
  useAppSettingsStore: () => ({
    getRevision: () => 'missing',
    flushSettings: vi.fn().mockResolvedValue(undefined),
    app: {
      autoRestartKernel: mocks.autoRestart,
      autoStartKernel: mocks.autoStart,
      kernel: { profile: 'profile', branch: 'Main' },
    },
  }),
  useProfilesStore: () => ({
    getRevision: () => 'missing',
    currentProfile: mocks.profile,
    getProfileById: () => mocks.profile,
  }),
  useNodeGroupsStore: () => ({ nodeGroups: mocks.groups }),
  useSubscribesStore: () => ({ subscribes: mocks.sources }),
  useRulesetsStore: () => ({ rulesets: [] }),
  useLogsStore: () => ({
    clearKernelLog: vi.fn(),
    recordKernelApiLog: vi.fn(),
    hydrateKernelLogs: vi.fn(),
    recordKernelLog: vi.fn(),
  }),
  usePluginsStore: () => ({
    plugins: mocks.plugins,
    onBeforeCoreStartTrigger: mocks.beforeStart,
    onBeforeCoreStopTrigger: vi.fn().mockResolvedValue(undefined),
    onCoreStoppedTrigger: mocks.stoppedHook,
    onCoreStartedTrigger: vi.fn().mockResolvedValue(undefined),
  }),
}))
vi.mock('@/utils', () => ({
  generateConfigFile: mocks.generate,
  getKernelFileName: () => 'sing-box',
  restoreProfile: () => structuredClone(mocks.restored),
  deepClone: (value: unknown) => JSON.parse(JSON.stringify(value)),
  getKernelRuntimeArgs: () => [],
  getKernelRuntimeEnv: () => ({}),
  eventBus: {
    on: (event: string, listener: (value: any) => void) => mocks.handlers.set(event, listener),
  },
  sleep: vi.fn(),
  replaceFileWithRollback: mocks.replace,
}))

import { destroyWebsocket, getConfigs, initWebsocket } from '@/api/kernel'
import {
  CoreApplySnapshot,
  FileExists,
  FindOwnedCore,
  StopOwnedCore,
  ReadFile,
  WriteFile,
} from '@/bridge'
import { CoreConfigStagedFilePath } from '@/constant/kernel'
import { PluginTrigger } from '@/enums/app'
import { useKernelApiStore } from '@/stores/kernelApi'
import { sleep } from '@/utils'
import { makeNodeCatalog, subscriptionNodeKey } from '@/utils/nodePreferences'

describe('kernel staged configuration integration', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    vi.mocked(FindOwnedCore).mockReset().mockResolvedValue(123)
    vi.mocked(ReadFile).mockReset().mockResolvedValue('{}')
    mocks.autoStart = false
    mocks.autoRestart = false
    mocks.handlers.clear()
    mocks.groups.splice(0)
    mocks.sources.splice(0)
    mocks.plugins.splice(0)
    vi.mocked(getConfigs)
      .mockReset()
      .mockResolvedValue({ mode: 'rule' } as any)
    vi.mocked(sleep).mockReset()
    setActivePinia(createPinia())
    mocks.profile = {
      id: 'profile',
      name: 'Profile',
      inbounds: [
        {
          id: 'http',
          tag: 'http',
          type: 'http',
          enable: true,
          http: { listen: { listen: '127.0.0.1', listen_port: 8080 }, users: [] },
        },
      ],
      outbounds: [],
      route: { default_interface: '', rule_set: [] },
      dns: { servers: [] },
      experimental: { clash_api: { external_controller: '127.0.0.1:20123' } },
      mixin: {},
      script: {},
      native: { endpoints: [{ tag: 'Profile endpoint', type: 'wireguard' }] },
    } as unknown as App.Profile
    mocks.restored = {
      ...structuredClone(mocks.profile),
      native: {
        endpoints: [{ tag: 'Generated subscription endpoint', type: 'wireguard' }],
        dnsServers: [{ tag: 'sub:generated:dns', type: 'udp', server: '1.1.1.1' }],
      },
    }
    mocks.generate.mockImplementation(
      async (_profile: App.Profile, beforeWrite: (config: unknown) => Promise<unknown>) => {
        await beforeWrite({ endpoints: [{ tag: 'Before plugin', type: 'wireguard' }] })
        return makeNodeCatalog('{}', 'profile', new Map())
      },
    )
    mocks.beforeStart.mockImplementation(async (config: unknown) => config)
    mocks.probe.mockReset().mockResolvedValue(false)
    mocks.check.mockResolvedValue(undefined)
    mocks.apply.mockResolvedValue({ state: 'applied', pid: 234 })
    mocks.start.mockResolvedValue(123)
    mocks.replace.mockResolvedValue(undefined)
    mocks.remove.mockResolvedValue(undefined)
  })

  it.each([true, false])(
    'preserves pending edits across a maintenance restart (exit first=%s)',
    async (exitFirst) => {
      const store = useKernelApiStore()
      store.running = true
      store.pid = 123
      mocks.handlers.get('profileChange')!({ id: 'profile' })
      await nextTick()
      expect(store.needRestart).toBe(true)
      if (exitFirst) {
        vi.mocked(FindOwnedCore).mockResolvedValueOnce(0)
        await store.syncManagedCore()
        expect(store.running).toBe(false)
      }
      mocks.autoRestart = true
      vi.mocked(FindOwnedCore).mockResolvedValueOnce(234)
      await store.syncManagedCore()
      await nextTick()
      expect(CoreApplySnapshot).not.toHaveBeenCalled()
      expect(store.pid).toBe(234)
      expect(store.needRestart).toBe(true)
    },
  )

  it.each([true, false])(
    'ignores a rename without losing pending edits (auto=%s)',
    async (auto) => {
      mocks.autoRestart = auto
      const store = useKernelApiStore()
      store.running = true
      store.pid = 123
      const rename = () =>
        mocks.handlers.get('profileChange')!({ id: 'profile', metadataOnly: true })
      rename()
      await nextTick()
      expect(store.needRestart).toBe(false)
      expect(CoreApplySnapshot).not.toHaveBeenCalled()
      await store.syncSubscriptionApplication({ batch: 'a', state: 'pending', reason: 'manual' })
      await nextTick()
      rename()
      await nextTick()
      expect(store.needRestart).toBe(true)
      expect(CoreApplySnapshot).not.toHaveBeenCalled()
    },
  )
  it.each([PluginTrigger.OnGenerate, PluginTrigger.OnBeforeCoreStart])(
    'keeps renames pending when an enabled %s plugin can consume the name',
    (trigger) => {
      mocks.plugins.push({ disabled: true, triggers: [trigger] })
      const store = useKernelApiStore()
      store.running = true
      const rename = () =>
        mocks.handlers.get('profileChange')!({ id: 'profile', metadataOnly: true })
      rename()
      expect(store.needRestart).toBe(false)
      mocks.plugins[0]!.disabled = false
      rename()
      expect(store.needRestart).toBe(true)
    },
  )
  it.each([true, false])(
    'keeps a matching process attached and preserves concurrent edits (modified=%s)',
    async (modified) => {
      mocks.autoRestart = true
      const store = useKernelApiStore()
      store.running = true
      store.pid = 123
      mocks.generate.mockResolvedValueOnce(makeNodeCatalog('{}', 'profile', new Map()))
      mocks.apply.mockImplementationOnce(async () => {
        if (modified) mocks.profile.name = 'Updated while applying'
        return { state: 'unchanged', pid: 123 }
      })
      mocks.handlers.get('profileChange')!({ id: 'profile' })
      await vi.waitFor(() => {
        expect(mocks.apply).toHaveBeenCalledOnce()
        expect(store.restarting).toBe(false)
      })
      expect(mocks.apply.mock.calls[0]![4]).toBe(true)
      expect(store.pid).toBe(123)
      expect(store.needRestart).toBe(modified)
      expect(StopOwnedCore).not.toHaveBeenCalled()
      expect(destroyWebsocket).not.toHaveBeenCalled()
      expect(initWebsocket).not.toHaveBeenCalled()
    },
  )
  it('review: a profile edit still restarts after a no-op save-only task', async () => {
    mocks.autoRestart = true
    const store = useKernelApiStore()
    store.running = true
    store.pid = 123
    await store.syncSubscriptionApplication({ batch: 'a', state: 'pending', reason: 'saveOnly' })
    await nextTick()
    mocks.handlers.get('profileChange')!({ id: 'profile' })
    await nextTick()
    expect(CoreApplySnapshot).toHaveBeenCalled()
  })

  it('defers application of partial updates and keeps other pending edits pending', async () => {
    mocks.autoRestart = true
    mocks.profile.outbounds = [{ outbounds: [{ type: 'Subscription', id: 's' }] }] as App.Outbound[]
    const store = useKernelApiStore()
    store.running = true
    store.pid = 123
    const notify = mocks.handlers.get('subscriptionsChange')!
    notify({ ids: ['unused'], deferApply: true })
    expect(store.needRestart).toBe(false)
    notify({ ids: ['s'], deferApply: true })
    await nextTick()
    notify({ ids: ['s'], deferApply: false })
    await nextTick()
    expect(store.needRestart).toBe(true)
    expect(CoreApplySnapshot).not.toHaveBeenCalled()
  })

  it.each(['pending', 'unchanged', 'applied'])(
    'separates a %s workflow result from a verified switch',
    async (state) => {
      mocks.autoRestart = true
      mocks.profile.outbounds = [
        { outbounds: [{ type: 'Subscription', id: 's' }] },
      ] as App.Outbound[]
      const store = useKernelApiStore()
      store.running = true
      store.pid = 123
      mocks.handlers.get('subscriptionsChange')!({
        ids: ['s'],
        deferApply: true,
        startSelection: 'before',
      })
      await nextTick()
      expect(await store.applyWorkflowChanges(999, ['s'])).toBe(false)
      expect(mocks.apply).not.toHaveBeenCalled()
      mocks.apply.mockResolvedValueOnce({ state, pid: state === 'applied' ? 234 : 123 })
      expect(await store.applyWorkflowChanges(123, ['s'])).toBe(state === 'pending' ? false : state)
      expect(mocks.apply).toHaveBeenCalledTimes(1)
      expect(mocks.apply.mock.calls[0]![6]).toMatchObject({
        subscription: true,
        startSelection: 'before',
      })
    },
  )

  it('checks versions after multiple workflow saves without restarting or replacing the websocket', async () => {
    mocks.autoRestart = true
    mocks.profile.outbounds = [{ outbounds: [{ type: 'Subscription', id: 's' }] }] as App.Outbound[]
    mocks.sources.push({
      id: 's',
      lastDiff: { version: 'pending', versionChanged: true },
    } as App.Subscription)
    const store = useKernelApiStore()
    store.running = true
    store.pid = 123
    await store.syncManagedCore(true)
    await nextTick()
    expect(store.selectionPending).toBe(true)
    expect(store.needRestart).toBe(true)
    expect(CoreApplySnapshot).not.toHaveBeenCalled()
    expect(destroyWebsocket).not.toHaveBeenCalled()
  })

  it('keeps relevant save-only changes pending without restarting', async () => {
    mocks.autoRestart = true
    mocks.profile.outbounds = [{ outbounds: [{ type: 'Subscription', id: 's' }] }] as App.Outbound[]
    const store = useKernelApiStore()
    store.running = true
    const status = { batch: 'b', state: 'pending', reason: 'saveOnly' } as const
    await store.syncSubscriptionApplication(status, ['other'])
    expect(store.needRestart).toBe(false)
    await store.syncSubscriptionApplication(status, ['s'])
    await nextTick()
    expect(store.needRestart).toBe(true)
    expect(CoreApplySnapshot).not.toHaveBeenCalled()
  })

  it('review: bootstrap respects paused recovery', async () => {
    mocks.autoStart = true
    const store = useKernelApiStore()
    vi.mocked(FindOwnedCore).mockResolvedValueOnce(0)
    vi.mocked(FileExists).mockImplementation(async (name) => name.includes('pending.json'))
    vi.mocked(ReadFile).mockImplementation(async (name) =>
      name.includes('pending.json') ? '{"Phase":"restoring"}' : '{}',
    )
    mocks.probe.mockResolvedValueOnce(false).mockResolvedValue(true)
    try {
      await store.initCoreState()
      expect(mocks.start).not.toHaveBeenCalled()
    } finally {
      vi.mocked(FileExists).mockReset()
      vi.mocked(ReadFile).mockResolvedValue('{}')
    }
  })

  it('confirms a WebSocket disconnect against the attached process', async () => {
    const store = useKernelApiStore()
    await store.initCoreState()
    const disconnect = vi.mocked(initWebsocket).mock.calls.at(-1)![0]!
    vi.mocked(FindOwnedCore).mockRejectedValueOnce(new Error('switch in progress'))
    disconnect()
    await nextTick()
    expect(store.running).toBe(true)
    vi.mocked(FindOwnedCore).mockResolvedValueOnce(0)
    disconnect()
    await vi.waitFor(() => expect(store.running).toBe(false))
    expect(store.pid).toBe(-1)
  })

  it('review: reconcile a core that exited after a successful apply', async () => {
    const store = useKernelApiStore()
    store.running = true
    store.pid = 123
    mocks.generate.mockImplementationOnce(async (_p, fn) => {
      await fn({})
      return makeNodeCatalog('{}', 'profile', new Map())
    })
    await store.restartCore()
    expect(store.pid).toBe(234)
    vi.mocked(CoreApplySnapshot).mockRejectedValueOnce(
      new Error('managed core does not match launch settings'),
    )
    vi.mocked(FindOwnedCore).mockResolvedValue(0)
    try {
      await store.restartCore().catch(() => undefined)
      expect(store.running).toBe(false)
    } finally {
      vi.mocked(FindOwnedCore).mockResolvedValue(123)
    }
  })

  it.each([
    ['Rule', 'rule'],
    ['Global', 'global'],
    ['DIRECT', 'direct'],
    ['rule', 'rule'],
    ['CustomMode', 'CustomMode'],
  ])('reads core mode %s as %s', async (mode, expected) => {
    const store = useKernelApiStore()
    vi.mocked(getConfigs).mockResolvedValueOnce({ ...store.config, mode })
    await store.refreshConfig()
    expect(store.config.mode).toBe(expected)
  })

  it('reads active detours from installed outbounds and endpoints', async () => {
    vi.mocked(ReadFile).mockResolvedValueOnce(
      JSON.stringify({
        outbounds: [{ tag: 'leaf', detour: 'first' }, { tag: 'direct' }],
        endpoints: [{ tag: 'wg', detour: 'leaf' }],
      }),
    )
    const store = useKernelApiStore()
    await store.refreshConfig()
    expect([...store.nodeDetours]).toEqual([
      ['leaf', 'first'],
      ['wg', 'leaf'],
    ])
    store.detachCore()
    expect(store.nodeDetours.size).toBe(0)
  })

  it('reconnects to an existing core using the generated identity catalog even after subscription changes', async () => {
    const key = subscriptionNodeKey('provider', 'stable-id')
    const catalog = makeNodeCatalog('{}', 'installed-profile', new Map([['old-name', key]]))
    vi.mocked(ReadFile).mockResolvedValueOnce('{}').mockResolvedValueOnce(JSON.stringify(catalog))
    const store = useKernelApiStore()
    await store.refreshConfig()
    expect(store.getNodePreferenceKey('old-name')).toBe(key)
    expect(store.getNodePreferenceKey('native')).toBe(
      JSON.stringify(['tag', 'installed-profile', 'native']),
    )
  })

  it.each(['missing', 'legacy', 'outdated', 'current'])(
    'rebuilds a pending review after reconnecting with a %s catalog',
    async (mode) => {
      mocks.autoRestart = true
      mocks.profile.outbounds = [
        { outbounds: [{ type: 'Subscription', id: 'source' }] },
      ] as App.Profile['outbounds']
      mocks.sources.push({
        id: 'source',
        proxies: [],
        lastDiff: {
          version: 'v2',
          versionChanged: true,
          added: [],
          changed: [],
          renamed: [],
          removed: [],
          alsoRenamed: [],
          dns: false,
          reordered: false,
        },
      } as unknown as App.Subscription)
      const catalog = {
        ...makeNodeCatalog('{}', 'profile', new Map()),
        subscriptionVersions:
          mode === 'legacy' ? undefined : { source: mode === 'current' ? 'v2' : 'v1' },
      }
      vi.mocked(ReadFile)
        .mockResolvedValueOnce('{}')
        .mockResolvedValueOnce(mode === 'missing' ? '' : JSON.stringify(catalog))
      const store = useKernelApiStore()
      await store.initCoreState()
      expect(store.needRestart).toBe(mode !== 'current')
      expect(store.selectionPending).toBe(mode !== 'current')
      expect(mocks.apply).not.toHaveBeenCalled()
    },
  )

  it('annotates the final plugin configuration while keeping the active config untouched on check failure', async () => {
    vi.mocked(FindOwnedCore).mockResolvedValueOnce(0)
    mocks.beforeStart.mockResolvedValue({
      endpoints: [{ tag: 'After plugin', type: 'tailscale', auth_key: 'private-key' }],
    })
    mocks.check.mockRejectedValue('decode config: endpoints[0]: unknown endpoint type: tailscale')
    const store = useKernelApiStore()

    await expect(store.startCore()).rejects.toThrow('endpoints[0] "After plugin" (tailscale)')

    expect(mocks.check).toHaveBeenCalledWith(
      'data/sing-box/sing-box',
      expect.arrayContaining(['check']),
      expect.any(Object),
    )
    expect(mocks.replace).not.toHaveBeenCalled()
    expect(mocks.start).not.toHaveBeenCalled()
    expect(mocks.remove).toHaveBeenLastCalledWith(expect.stringContaining(CoreConfigStagedFilePath))
    expect(store.starting).toBe(false)
  })

  it('keeps the existing service running on preflight failure or stale input', async () => {
    const store = useKernelApiStore()
    store.running = true
    store.pid = 123
    mocks.check.mockRejectedValueOnce('bad config')
    await expect(store.restartCore()).rejects.toBeDefined()
    mocks.check.mockImplementationOnce(async () => {
      mocks.profile.name = 'changed'
    })
    await expect(store.restartCore()).rejects.toThrow('Configuration changed')
    expect(StopOwnedCore).not.toHaveBeenCalled()
    expect(mocks.replace).not.toHaveBeenCalled()
    expect(store.running).toBe(true)
    expect(store.restarting).toBe(false)
  })
  it('cancels a manual selection by its token without deleting a replacement by name', async () => {
    const store = useKernelApiStore()
    store.running = true
    store.pid = 123
    mocks.apply.mockResolvedValueOnce({
      state: 'pending',
      pid: 123,
      review: { token: 'once', groups: [] },
    })
    await store.restartCore()
    expect(mocks.discard).toHaveBeenCalledWith(mocks.apply.mock.calls[0]![1], 'once')
    expect(mocks.remove).not.toHaveBeenCalled()
    expect(store.pid).toBe(123)
    expect(store.selectionPending).toBe(true)
  })

  it('validates and generates once before stopping the old core', async () => {
    const store = useKernelApiStore()
    store.running = true
    store.pid = 123
    mocks.probe.mockResolvedValueOnce(false).mockResolvedValue(true)
    mocks.generate.mockImplementationOnce(async (_p, fn) => {
      await fn({})
      return makeNodeCatalog('{}', 'profile', new Map())
    })
    await store.restartCore()
    expect(mocks.check).toHaveBeenCalledBefore(mocks.apply)
    expect(mocks.apply.mock.calls[0]![4]).toBe(false)
    expect(StopOwnedCore).not.toHaveBeenCalled()
    expect(store.pid).toBe(234)
    expect(mocks.generate).toHaveBeenCalledOnce()
    expect(mocks.beforeStart).toHaveBeenCalledOnce()
  })

  it('keeps a failed revision pending after the server restored the prior core', async () => {
    const store = useKernelApiStore()
    store.running = true
    store.pid = 123
    mocks.generate.mockResolvedValueOnce(makeNodeCatalog('{}', 'profile', new Map()))
    mocks.apply.mockResolvedValueOnce({ state: 'restored', pid: 345 })
    await expect(store.restartCore()).rejects.toThrow('restored')
    expect(store.pid).toBe(345)
    expect(store.running).toBe(true)
    expect(store.needRestart).toBe(true)
    expect(mocks.apply).toHaveBeenCalledOnce()
  })

  it('edits only the installed inbound and keeps installed native endpoints, DNS and rules', async () => {
    const installed = {
      inbounds: [
        {
          type: 'http',
          tag: 'http',
          listen: '127.0.0.1',
          listen_port: 8080,
          tcp_keep_alive: '45s',
        },
      ],
      endpoints: mocks.restored.native!.endpoints,
      dns: { servers: mocks.restored.native!.dnsServers },
      route: { rules: [{ domain: 'old.invalid' }] },
    }
    let text = JSON.stringify(installed)
    vi.mocked(ReadFile).mockImplementation(async (path) =>
      path.endsWith('node-identities.json') ? '' : text,
    )
    vi.mocked(WriteFile).mockImplementationOnce(async (_, value) => {
      text = value
      return ''
    })
    const store = useKernelApiStore()
    await store.initCoreState()
    store.needRestart = true
    await store.updateConfig('http', 9090)
    expect(JSON.parse(text)).toEqual({
      ...installed,
      inbounds: [{ ...installed.inbounds[0], listen_port: 9090 }],
    })
    expect(mocks.generate).not.toHaveBeenCalled()
    expect(mocks.apply).toHaveBeenCalledOnce()
    expect(StopOwnedCore).not.toHaveBeenCalled()
    expect(store.needRestart).toBe(true)
    expect(store.running).toBe(true)
  })

  it('never replaces files or stops an already owned core if its controller is unavailable', async () => {
    vi.mocked(getConfigs).mockRejectedValueOnce(new Error('unreachable'))
    const store = useKernelApiStore()
    await store.startCore()
    expect(store.running).toBe(true)
    expect(store.controllerError).toBe(true)
    expect(store.pid).toBe(123)
    expect(mocks.generate).not.toHaveBeenCalled()
    expect(mocks.start).not.toHaveBeenCalled()
    expect(StopOwnedCore).not.toHaveBeenCalled()
  })

  it.each(['immediate', 'waiting', 'readiness', 'refresh'])(
    'rejects a core exit during %s and allows a clean retry',
    async (stage) => {
      vi.mocked(FindOwnedCore).mockResolvedValue(0)
      let exit: (message: string) => Promise<void>
      mocks.start.mockImplementationOnce(async (...args: any[]) => {
        exit = args[3]
        if (stage === 'immediate') await exit('process exited')
        return 123
      })
      mocks.probe
        .mockReset()
        .mockResolvedValueOnce(false)
        .mockImplementation(async () => {
          if (stage === 'readiness') await exit('process exited')
          return stage !== 'waiting'
        })
      vi.mocked(sleep).mockImplementationOnce(async () => {
        await exit('process exited')
      })
      if (stage === 'refresh')
        vi.mocked(getConfigs).mockImplementationOnce(async () => {
          await exit('process exited')
          return { mode: 'rule' } as any
        })
      const store = useKernelApiStore()
      await expect(store.startCore()).rejects.toBeDefined()
      expect(store.running).toBe(false)
      expect(store.pid).toBe(-1)
      expect(store.starting).toBe(false)
      expect(mocks.stoppedHook).toHaveBeenCalledOnce()
      const previousExit = exit!
      mocks.probe.mockReset().mockResolvedValueOnce(false).mockResolvedValue(true)
      mocks.start.mockResolvedValue(456)
      await store.startCore()
      await previousExit('late callback from first attempt')
      expect(store.running).toBe(true)
      expect(store.pid).toBe(456)
    },
  )

  it('cleans up a failed final API initialization before retrying', async () => {
    vi.mocked(FindOwnedCore).mockResolvedValue(0)
    mocks.probe.mockReset().mockResolvedValueOnce(false).mockResolvedValue(true)
    vi.mocked(getConfigs).mockRejectedValueOnce(new Error('connection refused'))
    const store = useKernelApiStore()
    await expect(store.startCore()).rejects.toThrow('connection refused')
    expect(store.running).toBe(false)
    expect(store.pid).toBe(-1)
    mocks.probe.mockReset().mockResolvedValueOnce(false).mockResolvedValue(true)
    await store.startCore()
    expect(store.running).toBe(true)
  })

  it('invalidates direct, individual-node and structural dynamic-group dependencies', () => {
    const store = useKernelApiStore()
    store.running = true
    mocks.groups.push(
      {
        id: 'manual',
        mode: 'manual',
        members: [{ subscription_id: 's', node_id: 'n' }],
      } as App.NodeGroup,
      { id: 'all', mode: 'filter', source_scope: 'all' } as App.NodeGroup,
      {
        id: 'selected',
        mode: 'filter',
        source_scope: 'selected',
        subscription_ids: ['s'],
      } as App.NodeGroup,
    )
    for (const member of [
      { type: 'Subscription', id: 's' },
      { type: 's', id: 'n' },
      ...['manual', 'all', 'selected'].map((id) => ({ type: 'NodeGroup', id })),
    ]) {
      mocks.profile.outbounds = [{ outbounds: [member] }] as App.Outbound[]
      store.needRestart = false
      mocks.handlers.get('subscriptionChange')!({ id: 's' })
      expect(store.needRestart).toBe(true)
      store.needRestart = false
      mocks.handlers.get('subscriptionsChange')!({ ids: ['s'] })
      expect(store.needRestart).toBe(true)
    }
    mocks.profile.outbounds = [
      { outbounds: [{ type: 'NodeGroup', id: 'selected' }] },
    ] as App.Outbound[]
    store.needRestart = false
    mocks.handlers.get('subscriptionChange')!({ id: 'unrelated' })
    expect(store.needRestart).toBe(false)
    mocks.handlers.get('nodeGroupChange')!({ id: 'selected' })
    expect(store.needRestart).toBe(true)
    mocks.profile.outbounds = [{ outbounds: [{ type: 'NodeGroup', id: 'all' }] }] as App.Outbound[]
    store.needRestart = false
    mocks.handlers.get('subscriptionChange')!({ id: 'newly-added-or-deleted' })
    expect(store.needRestart).toBe(true)
  })

  it('cleans up the spawned PID on readiness timeout and emits stop only once for a late exit', async () => {
    vi.mocked(FindOwnedCore).mockResolvedValueOnce(0)
    let now = 0
    const clock = vi.spyOn(Date, 'now').mockImplementation(() => now)
    let exit: (message: string) => Promise<void>
    mocks.start.mockImplementationOnce(async (...args: any[]) => {
      exit = args[3]
      return 123
    })
    mocks.probe.mockReset().mockResolvedValue(false)
    vi.mocked(sleep).mockImplementation(async () => {
      now = 31_000
    })
    try {
      const store = useKernelApiStore()
      await expect(store.startCore()).rejects.toContain('timed out')
      expect(StopOwnedCore).toHaveBeenCalledWith(123, 3)
      expect(store.running).toBe(false)
      expect(store.pid).toBe(-1)
      await exit!('late exit')
      expect(mocks.stoppedHook).toHaveBeenCalledOnce()
    } finally {
      clock.mockRestore()
    }
  })
  it('does not adopt a foreign controller or stop its listener', async () => {
    vi.mocked(FindOwnedCore).mockResolvedValueOnce(0).mockResolvedValueOnce(0)
    mocks.probe.mockResolvedValue(true)
    const store = useKernelApiStore()
    await store.initCoreState()
    expect(store.running).toBe(false)
    await expect(store.startCore()).rejects.toThrow('another process')
    expect(mocks.start).not.toHaveBeenCalled()
    expect(StopOwnedCore).not.toHaveBeenCalled()
  })

  it('finishes a stop when the exit event is lost and ignores its late delivery', async () => {
    vi.mocked(FindOwnedCore).mockResolvedValueOnce(0)
    const store = useKernelApiStore()
    mocks.probe.mockResolvedValueOnce(false).mockResolvedValue(true)
    await store.startCore()
    const lateExit = mocks.start.mock.calls[0]![3]
    await store.stopCore()
    expect(store.running).toBe(false)
    expect(store.stopping).toBe(false)
    await lateExit()
    expect(mocks.stoppedHook).toHaveBeenCalledOnce()
  })
})
