import { createPinia, setActivePinia } from 'pinia'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

const { writeFile, getSystemProxy, getProxyEndpoint } = vi.hoisted(() => ({
  writeFile: vi.fn().mockResolvedValue(undefined),
  getSystemProxy: vi.fn().mockResolvedValue(''),
  getProxyEndpoint: vi.fn(),
}))

vi.mock('@/bridge', () => ({
  FileExists: vi.fn().mockResolvedValue(false),
  RemoveFile: vi.fn().mockResolvedValue(undefined),
  ReadFile: vi.fn(),
  WriteFile: writeFile,
  Requests: vi.fn(),
  GetSystemProxy: getSystemProxy,
  ReadDir: vi.fn().mockResolvedValue([]),
}))

vi.mock('vue-i18n', () => ({
  useI18n: () => ({
    t: (key: string) => key,
  }),
}))

vi.mock('@/lang', () => ({
  default: {
    global: {
      t: (key: string) => key,
      locale: { value: 'en' },
      availableLocales: ['en'],
    },
  },
  loadLocale: vi.fn(),
}))

vi.mock('@/utils/env', () => ({
  APP_TITLE: 'GUI.for.SingBox',
  APP_VERSION: 'test-version',
  APP_VERSION_API: 'test-version-api',
  APP_LOCALES_URL: '',
  PROJECT_URL: '',
  TG_GROUP: '',
  TG_CHANNEL: '',
  isDev: false,
}))

vi.mock('@/stores/kernelApi', () => ({
  useKernelApiStore: () => ({
    getProxyEndpoint,
  }),
}))

vi.mock('@/stores/env', () => ({
  useEnvStore: () => ({
    env: {},
  }),
}))

import * as browserBridge from '@/bridge/browser/go/bridge/App'

import { ReadFile, Requests } from '@/bridge'
import { DefaultSubscribeScript, SubscribesFilePath } from '@/constant/app'
import { RequestMethod, RequestProxyMode } from '@/enums/app'
import { useAppSettingsStore } from '@/stores/appSettings'
import { useProfilesStore } from '@/stores/profiles'
import { useResourceVersions } from '@/stores/resourceVersions'
import { useSubscribesStore } from '@/stores/subscribes'
import { eventBus } from '@/utils/eventBus'
import { retryTargets } from '@/utils/subscriptionBatch'

import type { Subscription } from '@/types/app'

function committedCache(path: string) {
  const call = writeFile.mock.calls.find(([name]) => name === SubscribesFilePath)!
  return call[2].Related.find((file: { path: string }) => file.path === path)?.content
}

const subscription = (id: string): Subscription => ({
  id,
  name: id,
  upload: 0,
  download: 0,
  total: 0,
  expire: 0,
  updateTime: 0,
  type: 'Http',
  url: 'https://example.test/sub',
  website: '',
  decryptPassword: '',
  path: `data/subscribes/${id}.json`,
  include: '',
  exclude: '',
  includeProtocol: '',
  excludeProtocol: '',
  proxyPrefix: '',
  requestProxyMode: RequestProxyMode.System,
  customProxy: '',
  proxies: [],
  disabled: false,
  inSecure: false,
  requestMethod: RequestMethod.Get,
  requestTimeout: 60,
  header: { request: {}, response: {} },
  script: '',
})

describe('subscribes store', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    Object.assign(window, {
      AsyncFunction: Object.getPrototypeOf(async function () {}).constructor,
    })
    vi.stubGlobal(
      'matchMedia',
      vi.fn().mockReturnValue({
        matches: false,
        addEventListener: vi.fn(),
        removeEventListener: vi.fn(),
      }),
    )
    writeFile.mockClear()
    vi.mocked(ReadFile).mockReset()
    getSystemProxy.mockReset()
    getSystemProxy.mockResolvedValue('')
    getProxyEndpoint.mockReset()
  })

  describe('selected updates', () => {
    const body = JSON.stringify([
      { type: 'trojan', tag: 'HK01', server: 'example.test', server_port: 443 },
    ])
    const file = (id: string) => ({
      ...subscription(id),
      type: 'File' as const,
      url: id + '.json',
      script: DefaultSubscribeScript,
    })
    const diff = (version: string): App.SubscriptionDiff => ({
      version,
      added: [],
      removed: [],
      changed: [],
      renamed: [],
      alsoRenamed: [],
      dns: false,
      reordered: false,
    })
    const commit = () => vi.spyOn(browserBridge, 'CommitSubscriptionBatch')
    afterEach(() => vi.restoreAllMocks())

    it.each([
      ['global', RequestProxyMode.Global, 'global', '10001'],
      ['legacy global', RequestProxyMode.Global, undefined, '10001'],
      ['explicit custom', RequestProxyMode.Global, 'subscription', '10002'],
      ['source custom', RequestProxyMode.Custom, 'subscription', '10002'],
      ['no configured global', RequestProxyMode.Global, 'global', ''],
    ] as const)('uses the previewed proxy scope for %s', async (_, mode, scope, expected) => {
      const settings = useAppSettingsStore()
      settings.app.requestProxyMode = RequestProxyMode.Custom
      settings.app.customProxy = expected ? 'http://127.0.0.1:10001' : ''
      const store = useSubscribesStore()
      store.subscribes = [
        {
          ...subscription('a'),
          requestProxyMode: mode,
          customProxy: 'http://127.0.0.1:10002',
          script: DefaultSubscribeScript,
        },
      ]
      useResourceVersions().versions[SubscribesFilePath] = 'current'
      const plan: browserBridge.WorkflowPreview = {
        id: 'work',
        executor: 'web',
        application: 'save',
        items: [
          {
            id: 'a',
            requestMode: 'custom',
            customProxySource: scope,
            afterUpdate: 'save',
            executor: 'web',
          },
        ],
        token: 'confirmation',
        subscriptionRevision: 'current',
      }
      vi.spyOn(browserBridge, 'ConfirmWebSubscriptionWorkflow').mockResolvedValue(true)
      vi.spyOn(browserBridge, 'CoreSelectionStamp').mockResolvedValue('stamp')
      const request = vi.mocked(Requests).mockReset()
      if (expected) request.mockRejectedValueOnce(new Error('end after proxy selection'))
      await store.updateSelected(['a'], undefined, undefined, undefined, plan)
      if (expected) {
        expect(request).toHaveBeenCalledTimes(1)
        expect(request.mock.calls[0]![0].options?.Proxy).toEqual('http://127.0.0.1:' + expected)
      } else expect(request).not.toHaveBeenCalled()
      expect(store.subscribes[0]!.customProxy).toEqual('http://127.0.0.1:10002')
    })

    it.each([DefaultSubscribeScript, '', undefined])(
      'binds a web-only preview once without restarting (script %s)',
      async (script) => {
        const store = useSubscribesStore()
        store.subscribes = [{ ...file('a'), script } as App.Subscription, file('other')]
        useResourceVersions().versions[SubscribesFilePath] = 'current'
        const plan: browserBridge.WorkflowPreview = {
          id: 'work',
          executor: 'web',
          application: 'save',
          items: [{ id: 'a', requestMode: 'file', afterUpdate: 'save', executor: 'web' }],
          token: 'confirmation',
          subscriptionRevision: 'current',
        }
        const confirm = vi
          .spyOn(browserBridge, 'ConfirmWebSubscriptionWorkflow')
          .mockResolvedValue(true)
        vi.spyOn(browserBridge, 'CoreSelectionStamp').mockResolvedValue('stamp')
        const rpc = commit().mockResolvedValue({
          ok: true,
          revision: 'next',
          diffs: { a: { ...diff('v1'), added: ['node'] } },
        })
        const update = (ids: string[]) =>
          store.updateSelected(ids, undefined, undefined, undefined, plan)
        await expect(update(['other'])).rejects.toThrow('workflowConflict')
        expect(confirm).not.toHaveBeenCalled()
        vi.mocked(ReadFile).mockImplementation(async (path) =>
          path === 'a.json' ? body : undefined!,
        )
        const emit = vi.spyOn(eventBus, 'emit')
        const result = await update(['a'])
        expect(result.items[0]?.state).toBe('updated')
        expect(confirm).toHaveBeenCalledExactlyOnceWith('confirmation')
        expect(rpc).toHaveBeenCalledTimes(1)
        expect(rpc.mock.calls[0]![0]).toMatchObject({
          revision: 'current',
          workflowToken: 'confirmation',
          items: [{ id: 'a' }],
        })
        expect(emit).toHaveBeenCalledExactlyOnceWith('subscriptionsChange', {
          ids: ['a'],
          startSelection: 'stamp',
          deferApply: true,
        })
        await expect(update(['a'])).rejects.toThrow('workflowConflict')
        expect(rpc).toHaveBeenCalledTimes(1)
      },
    )

    it('does no work for empty, removed, disabled, busy and manual selections', async () => {
      const store = useSubscribesStore()
      store.subscribes = [
        file('other'),
        { ...file('busy'), updating: true },
        { ...file('manual'), type: 'Manual' },
        { ...file('off'), disabled: true },
      ]
      const rpc = commit()
      expect((await store.updateSelected([])).items).toEqual([])
      const report = await store.updateSelected(['off', 'missing', 'busy', 'manual', 'manual'])
      expect(report.items.map((i) => i.reason)).toEqual(['disabled', 'missing', 'busy', 'manual'])
      expect(retryTargets(report)).toEqual([])
      expect(ReadFile).not.toHaveBeenCalled()
      expect(rpc).not.toHaveBeenCalled()
      expect(store.getSubscribeById('busy')!.updating).toBe(true)
    })

    it('saves a fixed, deduplicated subset once, defers application and never reports request secrets', async () => {
      const store = useSubscribesStore()
      const source = {
        ...subscription('http'),
        requestProxyMode: RequestProxyMode.System,
        script: DefaultSubscribeScript,
      }
      store.subscribes = [file('a'), source, file('failed'), file('other')]
      vi.mocked(ReadFile).mockImplementation(async (path) => {
        if (path === 'failed.json') throw Error('sensitive-source')
        if (path === 'a.json') return body
        return undefined!
      })
      vi.mocked(Requests).mockResolvedValueOnce({ status: 200, headers: {}, body } as Awaited<
        ReturnType<typeof Requests>
      >)
      const rpc = commit().mockResolvedValue({
        ok: true,
        revision: 'after',
        diffs: { http: { ...diff('v1'), added: ['node'] }, a: { ...diff('v2'), added: ['node'] } },
      })
      const emit = vi.spyOn(eventBus, 'emit')
      const selection = ['http', 'a', 'failed', 'http']
      const progress = vi.fn()
      const work = store.updateSelected(selection, RequestProxyMode.None, progress)
      selection.push('other')
      const report = await work
      expect(report.items.map((i) => i.state)).toEqual(['updated', 'updated', 'failed'])
      expect(retryTargets(report)).toEqual(['failed'])
      expect(JSON.stringify(report)).not.toContain('sensitive-source')
      expect(JSON.stringify(report)).not.toContain(source.url)
      expect(rpc).toHaveBeenCalledTimes(1)
      expect(rpc.mock.calls[0]![0].items.map((i) => i.id)).toEqual(['http', 'a'])
      expect(JSON.stringify(rpc.mock.calls)).not.toContain(source.url)
      expect(emit).toHaveBeenCalledExactlyOnceWith('subscriptionsChange', {
        ids: ['http', 'a'],
        deferApply: true,
      })
      expect(store.getSubscribeById('http')).toMatchObject({
        requestProxyMode: RequestProxyMode.System,
        updating: false,
      })
      expect(store.getSubscribeById('other')!.updateTime).toBe(0)
      expect(getSystemProxy).not.toHaveBeenCalled()
      expect(useResourceVersions().versions[SubscribesFilePath]).toBe('after')
      expect(progress.mock.calls.map((c) => c[0])).toEqual(
        expect.arrayContaining(['preparing', 'fetching', 'parsing', 'saving', 'done']),
      )
    })

    it.each(['conflict', 'rollback', 'save', 'unknown'] as const)(
      'never publishes a failed %s commit',
      async (code) => {
        const store = useSubscribesStore()
        store.subscribes = [file('a')]
        vi.mocked(ReadFile).mockResolvedValue(body)
        const rpc = commit()
        if (code === 'unknown') rpc.mockRejectedValueOnce(Error('disconnected'))
        else rpc.mockResolvedValueOnce({ ok: false, code })
        const emit = vi.spyOn(eventBus, 'emit')
        const report = await store.updateSelected(['a'])
        expect(report.items[0]).toMatchObject({
          state: code === 'conflict' ? 'conflict' : 'failed',
          reason: code,
          retryable: code === 'save',
        })
        expect(store.subscribes[0]).toMatchObject({ updating: false, updateTime: 0 })
        expect(emit).not.toHaveBeenCalled()
        expect(writeFile).not.toHaveBeenCalled()
      },
    )

    it('saves provider announcements without scheduling application or replaying the hook', async () => {
      const store = useSubscribesStore()
      const previous = {
        ...file('a'),
        proxies: [{ id: 'n', tag: 'HK01', type: 'trojan' }],
        lastDiff: diff('same'),
      }
      previous.script =
        'const onSubscribe = async (proxies, subscription) => { subscription.announcement=(subscription.announcement||"")+"x"; return {proxies,subscription} }'
      store.subscribes = [previous]
      vi.mocked(ReadFile).mockResolvedValue(body)
      const rpc = commit().mockResolvedValue({
        ok: true,
        revision: 'after',
        diffs: { a: diff('same') },
      })
      const emit = vi.spyOn(eventBus, 'emit')
      const report = await store.updateSelected(['a'])
      expect(report.items[0]?.state).toBe('unchanged')
      expect(rpc.mock.calls[0]![0].items[0]?.fields.announcement).toBe('x')
      expect(emit).not.toHaveBeenCalled()
    })

    it('rejects an oversized UTF-8 RPC body before transport', async () => {
      const fetch = vi.spyOn(globalThis, 'fetch')
      const result = await browserBridge.CommitSubscriptionBatch({
        batchId: 'batch',
        revision: 'v',
        items: [
          {
            id: 'a',
            previous: 'missing',
            target: 'missing',
            fields: {},
            cache: '港'.repeat(6 * 1024 * 1024),
          },
        ],
      })
      expect(result).toEqual({ ok: false, code: 'oversize' })
      expect(fetch).not.toHaveBeenCalled()
    })

    it('preserves existing nodes if malformed base64 converts to an empty list', async () => {
      const store = useSubscribesStore()
      store.subscribes = [{ ...file('a'), proxies: [{ id: 'n', tag: 'HK', type: 'trojan' }] }]
      vi.mocked(ReadFile).mockImplementation(async (path) =>
        path === 'a.json' ? 'not-subscription' : body,
      )
      const rpc = commit()
      const result = await store.updateSelected(['a'])
      expect(result.items[0]).toMatchObject({ state: 'failed', reason: 'parse' })
      expect(store.subscribes[0]?.proxies).toHaveLength(1)
      expect(rpc).not.toHaveBeenCalled()
    })

    it('rejects source edits from scripts and discards work after session change', async () => {
      const store = useSubscribesStore()
      const a = file('a')
      a.script =
        'const onSubscribe = async (proxies,subscription)=>({proxies,subscription:{...subscription,url:"other"}})'
      store.subscribes = [a, file('b')]
      vi.mocked(ReadFile).mockResolvedValue(body)
      const rpc = commit()
      expect((await store.updateSelected(['a'])).items[0]?.reason).toBe('unsupported')
      let valid = true
      await store.updateSelected(
        ['b'],
        undefined,
        (phase) => {
          if (phase === 'parsing') valid = false
        },
        () => valid,
      )
      expect(rpc).not.toHaveBeenCalled()
    })
  })

  it('adds a new subscription to the default selector and urltest groups', async () => {
    const appSettingsStore = useAppSettingsStore()
    const profilesStore = useProfilesStore()
    const subscribesStore = useSubscribesStore()
    const profile = {
      id: 'profile-id',
      outbounds: [
        {
          id: 'outbound-select',
          tag: '🚀 节点选择',
          type: 'selector',
          outbounds: [{ id: 'outbound-urltest', type: 'Built-in', tag: '🎈 自动选择' }],
        },
        {
          id: 'outbound-urltest',
          tag: '🎈 自动选择',
          type: 'urltest',
          outbounds: [],
        },
      ],
    } as IProfile
    profilesStore.profiles = [profile]
    appSettingsStore.app.kernel.profile = profile.id

    await subscribesStore.addSubscribe(subscription('sub-id'))

    expect(profile.outbounds[0]!.outbounds).toContainEqual({
      id: 'sub-id',
      tag: 'sub-id',
      type: 'Subscription',
    })
    expect(profile.outbounds[1]!.outbounds).toContainEqual({
      id: 'sub-id',
      tag: 'sub-id',
      type: 'Subscription',
    })
  })

  it('does not duplicate an existing subscription reference in default groups', async () => {
    const appSettingsStore = useAppSettingsStore()
    const profilesStore = useProfilesStore()
    const subscribesStore = useSubscribesStore()
    const existingRef = { id: 'sub-id', tag: 'sub-id', type: 'Subscription' as const }
    const profile = {
      id: 'profile-id',
      outbounds: [
        {
          id: 'outbound-select',
          tag: '🚀 节点选择',
          type: 'selector',
          outbounds: [{ ...existingRef }],
        },
        {
          id: 'outbound-urltest',
          tag: '🎈 自动选择',
          type: 'urltest',
          outbounds: [{ ...existingRef }],
        },
      ],
    } as IProfile
    profilesStore.profiles = [profile]
    appSettingsStore.app.kernel.profile = profile.id

    await subscribesStore.addSubscribe(subscription('sub-id'))

    expect(profile.outbounds[0]!.outbounds).toHaveLength(1)
    expect(profile.outbounds[1]!.outbounds).toHaveLength(1)
  })

  it('removes a deleted subscription reference from every profile outbound group', async () => {
    const profilesStore = useProfilesStore()
    const subscribesStore = useSubscribesStore()
    const deletedRef = { id: 'sub-id', tag: 'sub-id', type: 'Subscription' as const }
    const keptRef = { id: 'other-sub-id', tag: 'other-sub-id', type: 'Subscription' as const }
    const firstProfile = {
      id: 'profile-1',
      outbounds: [
        {
          id: 'outbound-select',
          tag: '🚀 节点选择',
          type: 'selector',
          outbounds: [
            { ...deletedRef },
            { id: 'selected-node', tag: 'Node', type: 'sub-id' },
            { ...keptRef },
          ],
        },
        {
          id: 'custom-urltest',
          tag: 'Custom Auto',
          type: 'urltest',
          outbounds: [{ ...deletedRef }],
        },
      ],
    } as IProfile
    const secondProfile = {
      id: 'profile-2',
      outbounds: [
        {
          id: 'custom-selector',
          tag: 'Custom Select',
          type: 'selector',
          outbounds: [{ ...deletedRef }],
        },
      ],
    } as IProfile
    profilesStore.profiles = [firstProfile, secondProfile]
    subscribesStore.subscribes = [subscription('sub-id'), subscription('other-sub-id')]

    await subscribesStore.deleteSubscribe('sub-id')

    expect(firstProfile.outbounds[0]!.outbounds).toEqual([{ ...keptRef }])
    expect(firstProfile.outbounds[1]!.outbounds).toEqual([])
    expect(secondProfile.outbounds[0]!.outbounds).toEqual([])
    expect(subscribesStore.getSubscribeById('sub-id')).toBeUndefined()
  })

  it('syncs current profile defaults and removes stale references from all profiles', async () => {
    const appSettingsStore = useAppSettingsStore()
    const profilesStore = useProfilesStore()
    const subscribesStore = useSubscribesStore()
    const staleRef = { id: 'stale-sub-id', tag: 'stale-sub-id', type: 'Subscription' as const }
    const firstProfile = {
      id: 'profile-1',
      outbounds: [
        {
          id: 'outbound-select',
          tag: '🚀 节点选择',
          type: 'selector',
          outbounds: [{ ...staleRef }],
        },
        {
          id: 'outbound-urltest',
          tag: '🎈 自动选择',
          type: 'urltest',
          outbounds: [],
        },
      ],
    } as IProfile
    const secondProfile = {
      id: 'profile-2',
      outbounds: [
        {
          id: 'outbound-select',
          tag: 'Another Select',
          type: 'selector',
          outbounds: [{ ...staleRef }],
        },
        {
          id: 'outbound-urltest',
          tag: 'Another Auto',
          type: 'urltest',
          outbounds: [],
        },
      ],
    } as IProfile
    profilesStore.profiles = [firstProfile, secondProfile]
    appSettingsStore.app.kernel.profile = firstProfile.id
    subscribesStore.subscribes = [subscription('sub-id'), subscription('other-sub-id')]

    await subscribesStore.syncSubscribeOutboundRefs()

    expect(firstProfile.outbounds[0]!.outbounds).toEqual([
      { id: 'sub-id', tag: 'sub-id', type: 'Subscription' },
      { id: 'other-sub-id', tag: 'other-sub-id', type: 'Subscription' },
    ])
    expect(firstProfile.outbounds[1]!.outbounds).toEqual([
      { id: 'sub-id', tag: 'sub-id', type: 'Subscription' },
      { id: 'other-sub-id', tag: 'other-sub-id', type: 'Subscription' },
    ])
    expect(secondProfile.outbounds[0]!.outbounds).toEqual([])
    expect(secondProfile.outbounds[1]!.outbounds).toEqual([])
  })

  it('updates share-link subscriptions without requiring the node-convert plugin', async () => {
    const subscribesStore = useSubscribesStore()
    subscribesStore.subscribes = [subscription('sub-share-link')].map((item) => ({
      ...item,
      script: 'const onSubscribe = async (proxies, subscription) => ({ proxies, subscription })',
    }))

    vi.mocked(Requests).mockResolvedValueOnce({
      status: 200,
      headers: {},
      body: 'ss://YWVzLTEyOC1nY206cGFzc3dvcmRAZXhhbXBsZS5jb206ODM4OA==#ss-node',
    } as Awaited<ReturnType<typeof Requests>>)

    await expect(subscribesStore.updateSubscribe('sub-share-link')).resolves.toBe(
      'Subscription [sub-share-link] updated successfully.',
    )

    expect(subscribesStore.subscribes[0]?.proxies).toEqual([
      expect.objectContaining({
        tag: 'ss-node',
        type: 'shadowsocks',
      }),
    ])
  })

  it('keeps reported usage across partial and missing headers during a node refresh', async () => {
    const store = useSubscribesStore()
    const item = {
      ...subscription('usage'),
      total: 100,
      upload: 10,
      download: 4,
      expire: 8000,
      script: 'const onSubscribe = async (proxies, subscription) => ({ proxies, subscription })',
    }
    store.subscribes = [item]
    const response = {
      status: 200,
      headers: { 'subscription-userinfo': 'UPLOAD=0; download=8; total=oops; expire=-8' },
      body: '{"outbounds":[{"tag":"node-a","type":"vmess"}]}',
    }
    vi.mocked(Requests).mockResolvedValueOnce(response)
    await store.updateSubscribe(item.id)
    const updated = store.subscribes[0]!
    expect(updated).toMatchObject({ upload: 0, download: 8, total: 100, expire: 8000 })
    expect(updated.usageUpdatedAt).toBeGreaterThan(0)
    const timestamp = updated.usageUpdatedAt
    vi.mocked(Requests).mockResolvedValueOnce({ ...response, headers: {} })
    await store.updateSubscribe(item.id)
    expect(updated).toMatchObject({
      upload: 0,
      download: 8,
      total: 100,
      expire: 8000,
      usageUpdatedAt: timestamp,
    })
  })

  it('keeps a proxy id when a subscription renames the same endpoint', async () => {
    const subscribesStore = useSubscribesStore()
    subscribesStore.subscribes = [subscription('sub-stable-id')].map((item) => ({
      ...item,
      proxies: [{ id: 'stable-node-id', tag: 'old-name', type: 'vmess' }],
      script: 'const onSubscribe = async (proxies, subscription) => ({ proxies, subscription })',
    }))
    vi.mocked(ReadFile).mockResolvedValue(
      JSON.stringify([
        { tag: 'old-name', type: 'vmess', server: 'node.example', server_port: 443, uuid: 'old' },
      ]),
    )
    vi.mocked(Requests).mockResolvedValueOnce({
      status: 200,
      headers: {},
      body: JSON.stringify({
        outbounds: [
          { tag: 'new-name', type: 'vmess', server: 'node.example', server_port: 443, uuid: 'new' },
        ],
      }),
    } as Awaited<ReturnType<typeof Requests>>)

    await subscribesStore.updateSubscribe('sub-stable-id')

    expect(subscribesStore.subscribes[0]?.proxies).toEqual([
      { id: 'stable-node-id', tag: 'new-name', type: 'vmess' },
    ])
  })

  it('falls back to the kernel proxy in webui when a subscription uses system mode but no system proxy is available', async () => {
    const appSettingsStore = useAppSettingsStore()
    const subscribesStore = useSubscribesStore()
    appSettingsStore.app.requestProxyMode = RequestProxyMode.Kernel
    getProxyEndpoint.mockReturnValue({
      schema: 'http',
      host: '127.0.0.1',
      port: 20122,
      username: '',
      password: '',
      proxyType: 'mixed',
    })
    subscribesStore.subscribes = [subscription('sub-webui-system-fallback')].map((item) => ({
      ...item,
      script: 'const onSubscribe = async (proxies, subscription) => ({ proxies, subscription })',
    }))

    vi.mocked(Requests).mockResolvedValueOnce({
      status: 200,
      headers: {},
      body: '{"outbounds":[{"tag":"node-a","type":"vmess"}]}',
    } as Awaited<ReturnType<typeof Requests>>)

    await expect(subscribesStore.updateSubscribe('sub-webui-system-fallback')).resolves.toBe(
      'Subscription [sub-webui-system-fallback] updated successfully.',
    )

    expect(Requests).toHaveBeenCalledWith(
      expect.objectContaining({
        options: expect.objectContaining({
          Proxy: 'http://127.0.0.1:20122',
        }),
      }),
    )
  })

  it('keeps failed subscription update results in bulk updates', async () => {
    const subscribesStore = useSubscribesStore()
    subscribesStore.subscribes = [subscription('sub-ok'), subscription('sub-fail')].map((item) => ({
      ...item,
      script: 'const onSubscribe = async (proxies, subscription) => ({ proxies, subscription })',
    }))

    vi.mocked(Requests)
      .mockResolvedValueOnce({
        status: 200,
        headers: {},
        body: '{"outbounds":[{"tag":"node-a","type":"vmess"}]}',
      } as Awaited<ReturnType<typeof Requests>>)
      .mockRejectedValueOnce(new Error('network down'))

    const result = await subscribesStore.updateSubscribes()

    expect(result).toEqual(
      expect.arrayContaining([
        expect.objectContaining({
          ok: true,
          id: 'sub-ok',
          result: 'Subscription [sub-ok] updated successfully.',
        }),
        expect.objectContaining({
          ok: false,
          id: 'sub-fail',
          result: 'Failed to update subscription [sub-fail]. Reason: network down',
        }),
      ]),
    )
  })

  it('throws the failed results when bulk updates request strict handling', async () => {
    const subscribesStore = useSubscribesStore()
    subscribesStore.subscribes = [subscription('sub-ok'), subscription('sub-fail')].map((item) => ({
      ...item,
      script: 'const onSubscribe = async (proxies, subscription) => ({ proxies, subscription })',
    }))

    vi.mocked(Requests)
      .mockResolvedValueOnce({
        status: 200,
        headers: {},
        body: '{"outbounds":[{"tag":"node-a","type":"vmess"}]}',
      } as Awaited<ReturnType<typeof Requests>>)
      .mockRejectedValueOnce(new Error('network down'))

    await expect(subscribesStore.updateSubscribes({ throwOnFailure: true })).rejects.toThrowError(
      'Failed to update subscription [sub-fail]. Reason: network down',
    )
  })
  it('persists mixed endpoint fields and imported DNS while preserving manual DNS overrides', async () => {
    const store = useSubscribesStore()
    const item = {
      ...subscription('endpoint-dns'),
      preferOutboundDns: true,
      outboundDns: ['https://manual.example/dns-query'],
      script: 'const onSubscribe = async (proxies, subscription) => ({ proxies, subscription })',
    }
    store.subscribes = [item]
    const endpoint = {
      type: 'wireguard',
      tag: 'WG',
      private_key: 'private',
      peers: [{ address: 'wg.example', port: 51820, public_key: 'public', reserved: [1, 2, 3] }],
      mtu: 1420,
    }
    vi.mocked(Requests).mockResolvedValueOnce({
      status: 200,
      headers: {},
      body: JSON.stringify({
        outbounds: [
          { type: 'vless', tag: 'VLESS', server: 'node.example', domain_resolver: 'provider' },
        ],
        endpoints: [endpoint],
        dns: {
          servers: [{ type: 'tls', tag: 'provider', server: '1.1.1.1' }],
          final: 'provider',
          rules: [{ domain: ['web.example'], server: 'provider' }],
        },
      }),
    } as Awaited<ReturnType<typeof Requests>>)
    await store.updateSubscribe(item.id)
    const result = store.subscribes[0]!
    expect(result.preferOutboundDns).toBe(true)
    expect(result.outboundDns).toEqual(item.outboundDns)
    expect(result.importedDns).toEqual({
      servers: [{ type: 'tls', tag: 'provider', server: '1.1.1.1' }],
      resolver: 'provider',
    })
    expect(result.proxies).toContainEqual(
      expect.objectContaining({ type: 'wireguard', kind: 'endpoint', tag: 'WG' }),
    )
    const cached = JSON.parse(committedCache(item.path))
    expect(cached).toContainEqual({ ...endpoint, _gui_kind: 'endpoint' })
    expect(cached[0].domain_resolver).toBe('provider')
  })

  it('refreshes endpoint identities across name and credential changes and clears stale imported DNS', async () => {
    const store = useSubscribesStore()
    const previous = {
      type: 'wireguard',
      tag: 'old',
      _gui_kind: 'endpoint',
      private_key: 'old-key',
      peers: [{ address: 'wg.example', port: 51820, public_key: 'old-public' }],
    }
    const item: Subscription = {
      ...subscription('endpoint-refresh'),
      preferOutboundDns: true,
      outboundDns: ['1.1.1.1'],
      importedDns: { servers: [{ type: 'local', tag: 'stale' }], resolver: 'stale' },
      proxies: [{ id: 'stable', tag: 'old', type: 'wireguard', kind: 'endpoint' }],
      script: 'const onSubscribe = async (proxies, subscription) => ({ proxies, subscription })',
    }
    store.subscribes = [item]
    vi.mocked(ReadFile).mockResolvedValue(JSON.stringify([previous]))
    vi.mocked(Requests).mockResolvedValueOnce({
      status: 200,
      headers: {},
      body: JSON.stringify({
        endpoints: [
          {
            ...previous,
            tag: 'new',
            private_key: 'rotated',
            peers: [{ address: 'wg.example', port: 51820, public_key: 'rotated-public' }],
          },
        ],
      }),
    } as Awaited<ReturnType<typeof Requests>>)
    await store.updateSubscribe(item.id)
    expect(store.subscribes[0]!.proxies).toEqual([
      { id: 'stable', tag: 'new', type: 'wireguard', kind: 'endpoint' },
    ])
    expect(store.subscribes[0]!.importedDns).toBeUndefined()
    expect(store.subscribes[0]!.outboundDns).toEqual(['1.1.1.1'])
  })

  it('keeps cached manual subscription DNS across refreshes', async () => {
    const store = useSubscribesStore()
    const item: Subscription = {
      ...subscription('manual-dns'),
      type: 'Manual',
      importedDns: { servers: [{ type: 'local', tag: 'provider' }], resolver: 'provider' },
      script: 'const onSubscribe = async (proxies, subscription) => ({ proxies, subscription })',
    }
    store.subscribes = [item]
    vi.mocked(ReadFile).mockResolvedValue(
      JSON.stringify([
        {
          type: 'tailscale',
          tag: 'TS',
          _gui_kind: 'endpoint',
          auth_key: 'secret',
          state_directory: 'data/ts',
        },
      ]),
    )
    await store.updateSubscribe(item.id)
    expect(store.subscribes[0]!.importedDns).toEqual(item.importedDns)
    expect(store.subscribes[0]!.proxies[0]!.kind).toBe('endpoint')
  })

  it('preserves the previous subscription and cache when endpoint validation fails', async () => {
    const store = useSubscribesStore()
    const item: Subscription = {
      ...subscription('bad-endpoint'),
      proxies: [{ id: 'old', tag: 'old', type: 'socks' }],
      importedDns: { servers: [{ type: 'local', tag: 'old' }] },
    }
    store.subscribes = [item]
    vi.mocked(Requests).mockResolvedValueOnce({
      status: 200,
      headers: {},
      body: JSON.stringify({ endpoints: [null] }),
    } as Awaited<ReturnType<typeof Requests>>)
    await expect(store.updateSubscribe(item.id)).rejects.toContain('must have a protocol type')
    expect(store.subscribes[0]!.proxies).toEqual(item.proxies)
    expect(store.subscribes[0]!.importedDns).toEqual(item.importedDns)
    expect(writeFile).not.toHaveBeenCalled()
  })

  it('prefixes node graph references and imported DNS detours together with their tags', async () => {
    const store = useSubscribesStore()
    const item = {
      ...subscription('prefixed'),
      proxyPrefix: 'Provider / ',
      script: 'const onSubscribe = async (proxies, subscription) => ({ proxies, subscription })',
    }
    store.subscribes = [item]
    vi.mocked(Requests).mockResolvedValueOnce({
      status: 200,
      headers: {},
      body: JSON.stringify({
        outbounds: [
          { type: 'socks', tag: 'entry', server: '1.2.3.4' },
          { type: 'trojan', tag: 'exit', detour: 'entry' },
          { type: 'selector', tag: 'choose', outbounds: ['entry', 'exit'], default: 'entry' },
        ],
        dns: { servers: [{ type: 'tls', tag: 'resolver', server: '1.1.1.1', detour: 'entry' }] },
      }),
    } as Awaited<ReturnType<typeof Requests>>)
    await store.updateSubscribe(item.id)
    const cache = JSON.parse(committedCache(item.path))
    expect(cache[1]).toMatchObject({ tag: 'Provider / exit', detour: 'Provider / entry' })
    expect(cache[2]).toMatchObject({
      tag: 'Provider / choose',
      default: 'Provider / entry',
      outbounds: ['Provider / entry', 'Provider / exit'],
    })
    expect(store.subscribes[0]!.importedDns!.servers[0]!.detour).toBe('Provider / entry')
  })
  it('reloads edited file-backed flat endpoint caches while preserving discovered DNS', async () => {
    const store = useSubscribesStore()
    const item: Subscription = {
      ...subscription('same-file'),
      type: 'File',
      url: 'data/subscribes/same-file.json',
      importedDns: { servers: [{ type: 'local', tag: 'provider' }], resolver: 'provider' },
      script: 'const onSubscribe = async (proxies, subscription) => ({ proxies, subscription })',
    }
    store.subscribes = [item]
    const endpoint = {
      type: 'tailscale',
      tag: 'TS',
      _gui_kind: 'endpoint',
      state_directory: 'data/ts',
    }
    vi.mocked(ReadFile).mockResolvedValue(JSON.stringify([endpoint]))
    await store.updateSubscribe(item.id)
    expect(store.subscribes[0]!.importedDns).toEqual(item.importedDns)
    expect(store.subscribes[0]!.proxies[0]).toMatchObject({
      type: 'tailscale',
      tag: 'TS',
      kind: 'endpoint',
    })
    expect(committedCache(item.url)).toBeUndefined()
  })
  it('preserves backend environment proxy handling instead of falling back to kernel when a system proxy exists', async () => {
    useAppSettingsStore().app.requestProxyMode = RequestProxyMode.Kernel
    getSystemProxy.mockResolvedValue('http://environment-proxy:8080')
    const store = useSubscribesStore()
    const s = store.getSubscribeTemplate('Environment proxy')
    s.requestProxyMode = RequestProxyMode.System
    store.subscribes = [s]
    vi.mocked(Requests).mockResolvedValueOnce({
      status: 200,
      headers: {},
      body: '{"outbounds":[{"tag":"node","type":"socks"}]}',
    } as any)
    await store.updateSubscribe(s.id)
    expect(Requests).toHaveBeenLastCalledWith(
      expect.objectContaining({ options: expect.objectContaining({ Proxy: '' }) }),
    )
    expect(getProxyEndpoint).not.toHaveBeenCalled()
  })
  it('generates prefixed file-backed nodes without overwriting the source', async () => {
    const store = useSubscribesStore()
    const item = {
      ...subscription('one'),
      type: 'File' as const,
      url: 'data/subscribes/one.json',
      proxyPrefix: 'Site / ',
      script: 'const onSubscribe = async (proxies, subscription) => ({ proxies, subscription })',
    }
    const original = JSON.stringify([
      { tag: 'HK', type: 'socks', server: '127.0.0.1', server_port: 1234 },
    ])
    vi.mocked(ReadFile).mockResolvedValue(original)
    store.subscribes = [item]
    await store.updateSubscribe(item.id)
    const node = store.subscribes[0]!.proxies[0]!
    expect(node.tag).toBe('Site / HK')
    expect(committedCache(item.url)).toBeUndefined()
    const saved = store.subscribes[0]!
    const processed = committedCache(saved.path)
    const cachePath = saved.path
    vi.mocked(ReadFile).mockImplementation(async (path) =>
      path === cachePath ? processed : original,
    )
    const { generateConfig } = await import('@/utils/generator')
    const profile = useProfilesStore().getProfileTemplate('sample')
    profile.outbounds[0]!.outbounds = [{ type: 'one', id: node.id, tag: node.tag }]
    const generate = () =>
      generateConfig(profile, {
        enableStableConfigCompat: false,
        enablePluginProcessing: false,
        enableMixinProcessing: false,
        enableScriptProcessing: false,
      })
    expect((await generate()).outbounds).toContainEqual(expect.objectContaining({ tag: node.tag }))
    saved.path = item.url
    expect((await generate()).outbounds).toContainEqual(expect.objectContaining({ tag: node.tag }))
  })

  it('commits a new cache with the profile and subscription metadata', async () => {
    const subscribesStore = useSubscribesStore()
    const profilesStore = useProfilesStore()
    const appSettingsStore = useAppSettingsStore()
    const profile = profilesStore.getProfileTemplate('default')
    profilesStore.profiles = [profile]
    appSettingsStore.app.kernel.profile = profile.id
    const writeProfilesSpy = vi.spyOn(profilesStore, 'writeProfiles').mockResolvedValue('')

    const customSub = {
      ...subscription('sub-custom'),
      type: 'Manual' as const,
      proxies: [{ id: 'n-1', tag: 'MySocks', type: 'socks' }],
    }
    const nodeJson = JSON.stringify([
      { type: 'socks', tag: 'MySocks', server: '1.2.3.4', server_port: 443 },
    ])
    await subscribesStore.addSubscribe(customSub, true, nodeJson)

    expect(writeFile).not.toHaveBeenCalled()
    expect(writeProfilesSpy).toHaveBeenCalledWith(
      expect.any(Array),
      [
        expect.objectContaining({ path: 'data/subscribes.yaml' }),
        { path: customSub.path, content: nodeJson },
      ],
      { [customSub.path]: 'missing' },
    )
    expect(subscribesStore.subscribes.some((s) => s.id === 'sub-custom')).toBe(true)
  })

  it('new login does not inherit permanently busy rows', async () => {
    setActivePinia(createPinia())
    const s = useSubscribesStore()
    const source = { ...subscription('a'), script: DefaultSubscribeScript }
    s.subscribes = [{ ...source }]
    vi.mocked(Requests).mockReset()
    let released!: () => void
    const fetching = new Promise<void>((resolve) => {
      released = resolve
    })
    vi.mocked(ReadFile).mockImplementation(async (path) =>
      path === SubscribesFilePath ? JSON.stringify([source]) : undefined!,
    )
    vi.mocked(Requests).mockImplementationOnce(async () => {
      await fetching
      throw new Error('unexpected network close')
    })
    let loggedIn = true
    const batch = s.updateSelected(['a'], RequestProxyMode.None, undefined, () => loggedIn)
    await vi.waitFor(() => expect(Requests).toHaveBeenCalled())
    loggedIn = false
    await s.setupSubscribes()
    released()
    await batch
    expect(s.getSubscribeById('a')?.updating).not.toBe(true)
  })
})
