import { createPinia, setActivePinia } from 'pinia'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { parse } from 'yaml'
const mocks = vi.hoisted(() => ({
  files: new Map<string, string>(),
  failPath: '',
  http: vi.fn(),
  app: { pluginSettings: {} as Record<string, any> },
}))
vi.mock('@/bridge', () => ({
  HttpGet: mocks.http,
  Requests: vi.fn(),
  FileExists: vi.fn(async (path: string) => mocks.files.has(path)),
  ReadFile: vi.fn(async (path: string) => {
    if (!mocks.files.has(path)) throw new Error('missing')
    return mocks.files.get(path)!
  }),
  WriteFile: vi.fn(
    async (
      path: string,
      content: string,
      opts?: { Related?: { path: string; content: string }[] },
    ) => {
      if (mocks.failPath === path || opts?.Related?.some((file) => file.path === mocks.failPath)) {
        mocks.failPath = ''
        throw new Error('disk full')
      }
      mocks.files.set(path, content)
      for (const file of opts?.Related ?? []) mocks.files.set(file.path, file.content)
    },
  ),
  RemoveFile: vi.fn(async (path: string) => mocks.files.delete(path)),
}))
vi.mock('@/stores', () => ({ useAppSettingsStore: () => ({ app: mocks.app }) }))
vi.mock('@/utils', () => ({
  ignoredError: async (fn: (...args: any[]) => any, ...args: any[]) => {
    try {
      return await fn(...args)
    } catch {
      return undefined
    }
  },
  isNumber: (value: unknown) => typeof value === 'number',
  omitArray: (items: any[], keys: string[]) =>
    items.map((item) =>
      Object.fromEntries(Object.entries(item).filter(([key]) => !keys.includes(key))),
    ),
  deepClone: (value: unknown) => JSON.parse(JSON.stringify(value)),
  confirm: vi.fn(),
  asyncPool: vi.fn(),
  stringifyNoFolding: JSON.stringify,
  readonly: (value: unknown) => value,
  base64Encode: (value: string) => btoa(value),
}))
import { PluginsFilePath } from '@/constant/app'

import { usePluginsStore } from '../plugins'
const configuration = (key: string, value: unknown): App.PluginConfiguration => ({
  id: key,
  title: key,
  description: '',
  key,
  value,
  component: 'Input',
  options: [],
})
const makePlugin = (): App.Plugin =>
  ({
    id: 'plugin-example',
    name: 'Example',
    description: '',
    tags: [],
    group: '',
    version: 'v1.0.0',
    type: 'Http',
    path: 'data/plugins/example.js',
    url: 'https://invalid.example/plugin.js',
    configuration: [configuration('saved', 'default')],
    triggers: [],
    menus: {},
    context: { profiles: {}, subscriptions: {}, rulesets: {}, plugins: {}, scheduledtasks: {} },
    disabled: true,
    status: 7,
    hasUI: false,
  }) as App.Plugin
const oldCode = 'export const version = 1'
const newCode = 'export const version = 2'
beforeEach(() => {
  setActivePinia(createPinia())
  vi.clearAllMocks()
  mocks.failPath = ''
  mocks.files.clear()
  mocks.files.set(makePlugin().path, oldCode)
  mocks.files.set(PluginsFilePath, JSON.stringify([makePlugin()]))
  mocks.app.pluginSettings = { 'plugin-example': { saved: 'custom', unknown: 42 } }
  mocks.http.mockResolvedValue({ status: 200, body: newCode })
})

describe('atomic plugin update', () => {
  it.each(['v1.0.1', 'v2.0.0'])(
    'keeps version/source/settings after %s download failure',
    async (version) => {
      mocks.http.mockRejectedValue(new Error('network failed'))
      const store = usePluginsStore()
      store.plugins.push(makePlugin())
      store.pluginHub.push({
        ...makePlugin(),
        version,
        disabled: false,
        status: 0,
        configuration: [],
      })
      await expect(store.updatePlugin('plugin-example')).rejects.toThrow('network failed')
      expect(store.plugins[0]?.version).toBe('v1.0.0')
      expect(store.hasNewPluginVersion(store.plugins[0]!)).toBe(true)
      expect(mocks.files.get(makePlugin().path)).toBe(oldCode)
      expect(mocks.app.pluginSettings['plugin-example']).toEqual({ saved: 'custom', unknown: 42 })
      expect(store.plugins[0]?.disabled).toBe(true)
    },
  )

  it('rolls source back if writing installed metadata fails', async () => {
    const store = usePluginsStore()
    store.plugins.push(makePlugin())
    store.pluginHub.push({ ...makePlugin(), version: 'v2.0.0' })
    mocks.failPath = PluginsFilePath
    await expect(store.updatePlugin('plugin-example')).rejects.toThrow('disk full')
    expect(mocks.files.get(makePlugin().path)).toBe(oldCode)
    expect(parse(mocks.files.get(PluginsFilePath)!)[0].version).toBe('v1.0.0')
    expect(store.plugins[0]?.version).toBe('v1.0.0')
    expect(mocks.app.pluginSettings['plugin-example']).toEqual({ saved: 'custom', unknown: 42 })
  })

  it('commits new source and major metadata while preserving user state', async () => {
    const store = usePluginsStore()
    store.plugins.push(makePlugin())
    store.pluginHub.push({
      ...makePlugin(),
      version: 'v2.0.0',
      disabled: false,
      status: 0,
      configuration: [configuration('added', 'new default'), configuration('saved', false)],
    } as App.Plugin)
    await store.updatePlugin('plugin-example')
    expect(store.plugins[0]).toMatchObject({
      version: 'v2.0.0',
      disabled: true,
      status: 7,
      updating: false,
    })
    expect(parse(mocks.files.get(PluginsFilePath)!)[0]).toMatchObject({
      version: 'v2.0.0',
      disabled: true,
      status: 7,
    })
    expect(mocks.files.get(makePlugin().path)).toBe(newCode)
    expect(store.getPluginCodefromCache('plugin-example')).toBe(newCode)
    expect(store.getPluginMetadata('plugin-example')).toMatchObject({
      saved: false,
      unknown: 42,
      added: 'new default',
    })
    expect(store.pluginHub[0]).not.toHaveProperty('updating')
  })
})

it('does not overwrite a plugin edited while its update downloads', async () => {
  let finish!: (value: { status: number; body: string }) => void
  mocks.http.mockImplementationOnce(
    () =>
      new Promise((resolve) => {
        finish = resolve
      }),
  )
  const store = usePluginsStore()
  store.plugins.push(makePlugin())
  store.pluginHub.push({ ...makePlugin(), version: 'v1.0.1' })
  const update = store.updatePlugin('plugin-example')
  await store.editPlugin('plugin-example', { ...makePlugin(), name: 'Edited locally' })
  finish({ status: 200, body: newCode })
  await expect(update).rejects.toThrow('Plugin changed during update')
  expect(store.plugins[0]?.name).toBe('Edited locally')
  expect(mocks.files.get(makePlugin().path)).toBe(oldCode)
})

it('keeps local metadata on disk-save failure and refreshes a later backend update', async () => {
  const store = usePluginsStore()
  store.plugins.push(makePlugin())
  mocks.failPath = PluginsFilePath
  await expect(
    store.editPlugin('plugin-example', { ...makePlugin(), name: 'Unsaved' }),
  ).rejects.toThrow('disk full')
  expect(store.plugins[0]?.name).toBe('Example')
  mocks.files.set(PluginsFilePath, JSON.stringify([{ ...makePlugin(), version: 'v2.0.0' }]))
  mocks.files.set(makePlugin().path, newCode)
  await store.reloadFromDisk()
  expect(store.plugins[0]?.version).toBe('v2.0.0')
  expect(store.getPluginCodefromCache('plugin-example')).toBe(newCode)
})

function stubPluginImports() {
  const revoke = vi.fn()
  const urlClass = class extends URL {
    static override createObjectURL(blob: Blob) {
      return 'data:text/javascript;base64,' + btoa(String(blob))
    }
    static override revokeObjectURL = revoke
  }
  vi.stubGlobal('URL', urlClass)
  vi.stubGlobal(
    'Blob',
    class {
      constructor(private parts: string[]) {}
      toString() {
        return this.parts.join('')
      }
    },
  )
  return revoke
}

it('shares pending module initialization and releases its URL across concurrent calls', async () => {
  const { PluginTriggerEvent } = await import('@/enums/app')
  const { ReadFile } = await import('@/bridge')
  const plugin = { ...makePlugin(), id: 'concurrent-plugin', disabled: false }
  mocks.files.set(
    plugin.path,
    `export default async (metadata) => {
    await Promise.resolve()
    globalThis.pluginInitCount++
    return { onTask: () => metadata.name }
  }`,
  )
  const revoke = stubPluginImports()
  vi.stubGlobal('pluginInitCount', 0)
  try {
    const store = usePluginsStore()
    store.plugins.push(plugin)
    const invoke = () => store.manualTrigger(plugin.id, PluginTriggerEvent.OnTask)
    expect(await Promise.all([invoke(), invoke()])).toEqual([plugin.name, plugin.name])
    expect(vi.mocked(ReadFile).mock.calls.filter(([path]) => path === plugin.path)).toHaveLength(1)
    expect((globalThis as any).pluginInitCount).toBe(1)
    expect(revoke).toHaveBeenCalledOnce()
    expect(Object.keys((globalThis as any).__GUI_FOR_CORES_PLUGIN_CONTEXT__)).toEqual([])
  } finally {
    vi.unstubAllGlobals()
  }
})

it('never caches a missing file as an editable empty plugin', async () => {
  const { PluginTriggerEvent } = await import('@/enums/app')
  const plugin = { ...makePlugin(), id: 'missing-file', type: 'File' as const, disabled: false }
  const store = usePluginsStore()
  store.plugins.push(plugin)
  mocks.files.delete(plugin.path)
  await expect(store.manualTrigger(plugin.id, PluginTriggerEvent.OnTask)).rejects.toContain(
    'missing',
  )
  expect(store.getPluginCodefromCache(plugin.id)).toBeUndefined()
})

it('rejects an empty HTTP response without erasing a working plugin', async () => {
  const plugin = makePlugin()
  const store = usePluginsStore()
  store.plugins.push(plugin)
  store.pluginHub.push({ ...plugin, version: 'v1.1' })
  mocks.http.mockResolvedValue({ status: 200, body: '  \n' })
  await expect(store.updatePlugin(plugin.id)).rejects.toThrow('Empty plugin response')
  expect(mocks.files.get(plugin.path)).toBe(oldCode)
  expect(store.plugins[0]?.version).toBe('v1.0.0')
})

it('disposes a failed install, leaves no hooks registered and allows retry', async () => {
  const { PluginTrigger } = await import('@/enums/app')
  const plugin = {
    ...makePlugin(),
    id: 'custom',
    disabled: false,
    type: 'File' as const,
    triggers: [PluginTrigger.OnGenerate],
  }
  const bad = `function onInstall(){throw Error("cannot install")}
function onDispose(){globalThis.disposals++}
function onGenerate(config){return {...config, touched:true}}`
  const store = usePluginsStore()
  mocks.files.set(PluginsFilePath, '[]')
  mocks.files.set(plugin.path, bad)
  stubPluginImports()
  vi.stubGlobal('disposals', 0)
  try {
    await expect(store.addPlugin(plugin)).rejects.toContain('cannot install')
    expect((globalThis as any).disposals).toBe(1)
    expect(store.plugins).toHaveLength(0)
    expect(store.getPluginCodefromCache(plugin.id)).toBeUndefined()
    expect(mocks.files.get(PluginsFilePath)).toBe('[]')
    expect(mocks.files.get(plugin.path)).toBe(bad)
    expect(await store.onGenerateTrigger({}, {} as App.Profile)).toEqual({})
    mocks.files.set(plugin.path, 'function onGenerate(config){return {...config, fresh:true}}')
    await store.addPlugin(plugin)
    expect(await store.onGenerateTrigger({}, {} as App.Profile)).toEqual({ fresh: true })
    await store.deletePlugin(plugin.id)
    expect(mocks.files.has(plugin.path)).toBe(true)
  } finally {
    vi.unstubAllGlobals()
  }
})

it('uses the saved plugin order immediately without reinitializing modules', async () => {
  const { PluginTrigger } = await import('@/enums/app')
  const plugins = ['one', 'two'].map((id) => ({
    ...makePlugin(),
    id,
    name: id,
    disabled: false,
    type: 'File' as const,
    path: 'data/plugins/' + id + '.js',
    triggers: [PluginTrigger.OnGenerate],
  }))
  mocks.files.set(PluginsFilePath, JSON.stringify(plugins))
  for (const plugin of plugins)
    mocks.files.set(
      plugin.path,
      `function onGenerate(config){config.order.push("${plugin.name}");return config}`,
    )
  const revoke = stubPluginImports()
  try {
    const store = usePluginsStore()
    await store.setupPlugins()
    const order = async () =>
      (await store.onGenerateTrigger({ order: [] }, {} as App.Profile)).order
    expect(await order()).toEqual(['one', 'two'])
    store.plugins.reverse()
    await store.savePlugins()
    expect(await order()).toEqual(['two', 'one'])
    expect(revoke).toHaveBeenCalledTimes(2)
  } finally {
    vi.unstubAllGlobals()
  }
})
