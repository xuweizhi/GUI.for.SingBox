import { defineStore } from 'pinia'
import { ref } from 'vue'

import { HttpGet, ReadFile, ReleaseResourceCache, Requests, WriteFile } from '@/bridge'
import { PluginHubFilePath, PluginsFilePath } from '@/constant/app'
import { PluginTrigger, PluginTriggerEvent, RequestMethod } from '@/enums/app'
import { useAppSettingsStore } from '@/stores'
import { normalizePluginCode } from '@/stores/pluginCompat'
import {
  ignoredError,
  isNumber,
  omitArray,
  deepClone,
  confirm,
  asyncPool,
  stringifyNoFolding,
  readonly,
  base64Encode,
} from '@/utils'
import { withConfigMutation, parseResourceList } from '@/utils/configPersistence'

import {
  readOptionalText,
  revisionOf,
  useResourceVersions,
  type ResourceSource,
} from './resourceVersions'

type PluginRuntimeCache = {
  plugin: App.Plugin
  code?: string
  module?: Promise<{ named: Recordable; defaults?: Recordable }>
}

const triggerEvents: Partial<Record<PluginTrigger, PluginTriggerEvent>> = {
  [PluginTrigger.OnManual]: PluginTriggerEvent.OnManual,
  [PluginTrigger.OnSubscribe]: PluginTriggerEvent.OnSubscribe,
  [PluginTrigger.OnGenerate]: PluginTriggerEvent.OnGenerate,
  [PluginTrigger.OnStartup]: PluginTriggerEvent.OnStartup,
  [PluginTrigger.OnShutdown]: PluginTriggerEvent.OnShutdown,
  [PluginTrigger.OnReady]: PluginTriggerEvent.OnReady,
  [PluginTrigger.OnReload]: PluginTriggerEvent.OnReload,
  [PluginTrigger.OnCoreStarted]: PluginTriggerEvent.OnCoreStarted,
  [PluginTrigger.OnCoreStopped]: PluginTriggerEvent.OnCoreStopped,
  [PluginTrigger.OnBeforeCoreStart]: PluginTriggerEvent.OnBeforeCoreStart,
  [PluginTrigger.OnBeforeCoreStop]: PluginTriggerEvent.OnBeforeCoreStop,
}

export const usePluginsStore = defineStore('plugins', () => {
  const appSettingsStore = useAppSettingsStore()
  const resources = useResourceVersions()
  const plugins = ref<App.Plugin[]>([])
  const pluginHub = ref<App.Plugin[]>([])
  const PluginsCache: Recordable<PluginRuntimeCache> = Object.create(null)
  const installingIDs = new Set<string>()
  const triggerConfig = (trigger: PluginTrigger) => ({
    fnName: triggerEvents[trigger]!,
    observers: plugins.value
      .filter((item) => !item.disabled && item.triggers.includes(trigger))
      .map(({ id }) => id),
  })

  const setupPlugins = async () => {
    const data = await readOptionalText(PluginsFilePath)
    const parsed = parseResourceList<App.Plugin>(data)
    for (const id of Object.keys(PluginsCache)) releasePluginRuntimeCache(id)
    plugins.value = parsed
    resources.track(PluginsFilePath, data)

    const list = await ignoredError(ReadFile, PluginHubFilePath)
    pluginHub.value = []
    if (list) {
      try {
        const cached = JSON.parse(list)
        if (Array.isArray(cached)) pluginHub.value = cached
      } catch (error) {
        console.warn('Invalid plugin hub cache:', error)
      }
    }

    for (const plugin of plugins.value) {
      upsertPluginCache(plugin)
    }
  }

  const upsertPluginCache = (plugin: App.Plugin, code?: string) => {
    const oldCache = PluginsCache[plugin.id]
    if (oldCache && code === undefined && oldCache.plugin.path === plugin.path) {
      oldCache.plugin = deepClone(plugin)
    } else {
      PluginsCache[plugin.id] = { plugin: deepClone(plugin), code }
    }
    return PluginsCache[plugin.id]!
  }

  const shouldResetPluginModule = (oldPlugin: App.Plugin, newPlugin: App.Plugin) => {
    return (
      oldPlugin.path !== newPlugin.path ||
      oldPlugin.disabled !== newPlugin.disabled ||
      oldPlugin.triggers.join('|') !== newPlugin.triggers.join('|') ||
      JSON.stringify(oldPlugin.menus) !== JSON.stringify(newPlugin.menus) ||
      JSON.stringify(oldPlugin.context) !== JSON.stringify(newPlugin.context)
    )
  }

  const createPluginSourceMapComment = (
    plugin: App.Plugin,
    originalCode: string,
    prependedLineCount = 0,
    appendedLineCount = 0,
  ) => {
    const createLineOnlySourceMapMappings = (
      mappedLineCount: number,
      prependedUnmappedLineCount = 0,
      appendedUnmappedLineCount = 0,
    ) => {
      const mappedLines = Array.from({ length: mappedLineCount }, (_, index) =>
        index === 0 ? 'AAAA' : 'AACA',
      )
      const prependedUnmappedLines = Array.from({ length: prependedUnmappedLineCount }, () => '')
      const appendedUnmappedLines = Array.from({ length: appendedUnmappedLineCount }, () => '')
      return [...prependedUnmappedLines, ...mappedLines, ...appendedUnmappedLines].join(';')
    }

    const sourceMap = {
      version: 3,
      file: plugin.path,
      sources: [plugin.path],
      sourcesContent: [originalCode],
      names: [],
      mappings: createLineOnlySourceMapMappings(
        originalCode.split('\n').length,
        prependedLineCount,
        appendedLineCount,
      ),
    }

    return `//# sourceMappingURL=data:application/json;charset=utf-8;base64,${base64Encode(JSON.stringify(sourceMap))}`
  }

  const resetPluginModuleCache = (id: string) => {
    const cache = PluginsCache[id]
    if (cache) delete cache.module
  }

  const releasePluginRuntimeCache = (id: string) => {
    resetPluginModuleCache(id)
    delete PluginsCache[id]
  }

  const ensurePluginRuntimeCache = (plugin: App.Plugin) => {
    if (!PluginsCache[plugin.id]) {
      upsertPluginCache(plugin)
    }
  }

  const disposePluginInstance = async (id: string) => {
    if (!PluginsCache[id]?.module) return
    await runPluginEvent(id, PluginTriggerEvent.OnDispose, [], {
      allowDisabled: true,
      allowUndefined: true,
    })
  }

  const initializePluginModule = async (id: string, cache: PluginRuntimeCache) => {
    if (cache.code === undefined) {
      cache.code = normalizePluginCode(cache.plugin, await ReadFile(cache.plugin.path))
    }

    const events = new Set<PluginTriggerEvent | string>([
      PluginTriggerEvent.OnEnabled,
      PluginTriggerEvent.OnDisabled,
      PluginTriggerEvent.OnDispose,
      PluginTriggerEvent.OnConfigure,
      PluginTriggerEvent.OnTask,
      PluginTriggerEvent.OnInstall,
      PluginTriggerEvent.OnUninstall,
    ])

    for (const trigger of cache.plugin.triggers) {
      const event = triggerEvents[trigger]
      event && events.add(event)
    }

    Object.values(cache.plugin.menus).forEach((fn) => {
      events.add(fn)
    })
    Object.values(cache.plugin.context).forEach((ctx) => {
      Object.values(ctx).forEach((fn) => {
        events.add(fn)
      })
    })

    const eventsStr = [...events].join('|')
    const code = cache.code
      .replace(new RegExp(`^const\\s+(${eventsStr})`, 'gm'), 'export const $1')
      .replace(new RegExp(`^function\\s+(${eventsStr})`, 'gm'), 'export function $1')
      .replace(new RegExp(`^async\\s+function\\s+(${eventsStr})`, 'gm'), 'export async function $1')

    const sourceMapComment = createPluginSourceMapComment(cache.plugin, code, 1, 0)
    const source = [
      `const Plugin = globalThis.__GUI_FOR_CORES_PLUGIN_CONTEXT__[import.meta.url]`,
      code,
      sourceMapComment,
    ].join('\n')
    const blob = new Blob([source], { type: 'text/javascript' })
    const url = URL.createObjectURL(blob)
    const contexts = ((globalThis as any).__GUI_FOR_CORES_PLUGIN_CONTEXT__ ??= Object.create(null))
    const metadata = getPluginMetadata(id, cache.plugin)
    contexts[url] = metadata
    try {
      const named = await import(/* @vite-ignore */ url)
      const defaults =
        typeof named.default === 'function' ? await named.default(metadata) : named.default
      return { named, defaults }
    } finally {
      delete contexts[url]
      URL.revokeObjectURL(url)
    }
  }

  const loadPluginModule = (id: string, cache: PluginRuntimeCache) => {
    if (!cache.module) {
      const pending = initializePluginModule(id, cache).catch((error) => {
        if (cache.module === pending) delete cache.module
        throw error
      })
      cache.module = pending
    }
    return cache.module
  }

  const runPluginEvent = async (
    id: string,
    event: PluginTriggerEvent,
    args: any[] = [],
    options?: { allowDisabled?: boolean; allowUndefined?: boolean; staged?: PluginRuntimeCache },
  ) => {
    const cache = options?.staged ?? PluginsCache[id]
    if (!cache) throw `${id} Not Found`
    const pluginName = cache.plugin.name
    if (cache.plugin.disabled && !options?.allowDisabled) {
      throw `${cache.plugin.name} is Disabled`
    }

    try {
      const pending = loadPluginModule(id, cache)
      const { defaults, named } = await pending
      if (!options?.staged && PluginsCache[id]?.module !== pending)
        throw new Error('Plugin was reloaded')
      const defaultHandler = defaults?.[event]
      const moduleHandler = named[event]
      if (typeof defaultHandler === 'function' && typeof moduleHandler === 'function') {
        console.warn(
          `[${cache.plugin.name}] ${event} is defined in both default export and named export. Using default export.`,
        )
      }
      const handler = defaultHandler || moduleHandler
      if (typeof handler !== 'function') {
        if (options?.allowUndefined) return
        throw new Error(`${event} is not defined`)
      }
      return await handler(...args)
    } catch (error: any) {
      throw `${pluginName} : ` + (error.message || error)
    }
  }

  const getPluginMetadata = (id: string, candidate?: App.Plugin) => {
    const lastConfiguration: Recordable = { time: 0, data: undefined }
    const buildConfiguration = (plugin: App.Plugin) => {
      const now = performance.now()
      if (lastConfiguration.data && now - lastConfiguration.time < 1000) {
        return lastConfiguration.data
      }

      const configuration: Recordable = {}
      for (const { key, value } of plugin.configuration) {
        configuration[key] = value
      }

      const userSettings = appSettingsStore.app.pluginSettings[plugin.id]
      if (userSettings) {
        for (const key in userSettings) {
          const value = userSettings[key]
          const fallback = configuration[key]
          const type = (item: unknown) => (Array.isArray(item) ? 'array' : typeof item)
          // Keep persisted overrides intact, but changed schema types use the new default.
          if (!Object.hasOwn(configuration, key) || type(value) === type(fallback)) {
            configuration[key] = value
          }
        }
      }

      lastConfiguration.time = now
      lastConfiguration.data = configuration
      return configuration
    }

    const lastPlugin: { time: number; data: App.Plugin | undefined } = { time: 0, data: undefined }
    const getPlugin = () => {
      const now = performance.now()
      if (lastPlugin.data && now - lastPlugin.time < 1000) {
        return lastPlugin.data
      }
      const cache = PluginsCache[id]
      const plugin = cache?.plugin || plugins.value.find((item) => item.id === id) || candidate
      if (!plugin) throw new Error()

      lastPlugin.time = now
      lastPlugin.data = plugin
      return plugin
    }

    const proxy = new Proxy({} as App.Plugin & Recordable, {
      get(_, p) {
        const plugin = getPlugin()
        if (typeof p === 'string' && p.startsWith('__v_')) {
          return Reflect.get(plugin, p)
        }

        let value
        if (Object.hasOwn(plugin, p)) {
          value = Reflect.get(plugin, p)
        } else {
          const configuration = buildConfiguration(plugin)
          value = Reflect.get(configuration, p)
        }

        if (p === 'status') return value

        return readonly(value)
      },

      set(_, p, newValue) {
        const plugin = getPlugin()

        if (p === 'status') {
          plugin.status = newValue
          if (PluginsCache[id]) void updatePluginState(plugin.id, plugin).catch(console.error)
          return true
        }

        console.warn(`[${plugin.name}] Property "${String(p)}" is read-only.`)
        return false
      },

      ownKeys() {
        const plugin = getPlugin()
        const configuration = buildConfiguration(plugin)
        return [...new Set([...Reflect.ownKeys(plugin), ...Reflect.ownKeys(configuration)])]
      },

      getOwnPropertyDescriptor() {
        return {
          enumerable: true,
          configurable: true,
        }
      },
    })

    return proxy
  }

  const isPluginUnavailable = (cache: undefined | PluginRuntimeCache): cache is undefined => {
    return !cache || !cache.plugin || cache.plugin.disabled
  }

  const reloadPlugin = async (plugin: App.Plugin, code = '') => {
    const { path } = plugin
    if (!code) {
      code = await ReadFile(path)
    }
    await disposePluginInstance(plugin.id)
    upsertPluginCache(plugin, normalizePluginCode(plugin, code))
  }

  const persistPlugins = (items: App.Plugin[], source?: ResourceSource) =>
    resources.saveResource(
      {
        path: PluginsFilePath,
        content: stringifyNoFolding(omitArray(items, ['updating', 'loading', 'running'])),
      },
      source,
    )
  const savePlugins = () => withConfigMutation(() => persistPlugins(plugins.value))

  const addPlugin = async (plugin: App.Plugin) => {
    if (getPluginById(plugin.id) || installingIDs.has(plugin.id))
      throw new Error('Plugin already installed')
    installingIDs.add(plugin.id)
    try {
      await _doUpdatePlugin(plugin, undefined, true)
    } finally {
      installingIDs.delete(plugin.id)
    }
  }

  const warnCleanup = (error: unknown) => console.warn('Plugin cleanup failed:', error)
  const deletePlugin = async (id: string) => {
    const idx = plugins.value.findIndex((v) => v.id === id)
    if (idx === -1) return
    const plugin = plugins.value[idx]!

    ensurePluginRuntimeCache(plugin)

    if (!plugin.disabled) {
      await runPluginEvent(id, PluginTriggerEvent.OnDisabled, [], {
        allowDisabled: true,
        allowUndefined: true,
      }).catch(warnCleanup)
    }

    await runPluginEvent(id, PluginTriggerEvent.OnUninstall, [], {
      allowDisabled: true,
      allowUndefined: true,
    }).catch(warnCleanup)
    await disposePluginInstance(id).catch(warnCleanup)

    await withConfigMutation(async () => {
      await persistPlugins(plugins.value.filter((item) => item.id !== id))
      plugins.value = plugins.value.filter((item) => item.id !== id)
      releasePluginRuntimeCache(id)
    })

    if (plugin.type === 'Http' && plugin.managedDigest) {
      await ReleaseResourceCache(plugin.path, plugin.managedDigest).catch(warnCleanup)
    }
    if (appSettingsStore.app.pluginSettings[plugin.id]) {
      if (await confirm('Tips', 'plugins.removeConfiguration').catch(() => 0)) {
        delete appSettingsStore.app.pluginSettings[plugin.id]
      }
    }
  }

  const editPlugin = async (id: string, newPlugin: App.Plugin) => {
    const idx = plugins.value.findIndex((v) => v.id === id)
    if (idx === -1) return
    const plugin = plugins.value[idx]!
    const oldPlugin = deepClone(PluginsCache[id]?.plugin || plugin)
    const shouldResetModule = shouldResetPluginModule(oldPlugin, newPlugin)
    const shouldEnable = oldPlugin.disabled && !newPlugin.disabled
    const shouldDisable = !oldPlugin.disabled && newPlugin.disabled

    if (shouldDisable) {
      await runPluginEvent(id, PluginTriggerEvent.OnDisabled, [], {
        allowDisabled: true,
        allowUndefined: true,
      }).catch(warnCleanup)
      await disposePluginInstance(id).catch(warnCleanup)
    }

    if (shouldResetModule && !shouldDisable) await disposePluginInstance(id)
    await withConfigMutation(async () => {
      const index = plugins.value.findIndex((item) => item.id === id)
      if (index === -1) throw new Error(`${id} Not Found`)
      const next = plugins.value.map((item, i) => (i === index ? newPlugin : item))
      await persistPlugins(next)
      plugins.value.splice(index, 1, newPlugin)
      if (shouldDisable) {
        releasePluginRuntimeCache(id)
      } else {
        upsertPluginCache(newPlugin)
        if (shouldResetModule) resetPluginModuleCache(id)
      }
    })

    if (shouldEnable) {
      upsertPluginCache(newPlugin)
      await runPluginEvent(newPlugin.id, PluginTriggerEvent.OnEnabled, [], {
        allowDisabled: true,
        allowUndefined: true,
      })
    }
  }

  const updatePluginState = (id: string, newPlugin: App.Plugin) =>
    withConfigMutation(async () => {
      const idx = plugins.value.findIndex((v) => v.id === id)
      if (idx === -1) return
      const current = plugins.value[idx]!
      const status = newPlugin.status
      const next = plugins.value.map((item, index) =>
        index === idx ? { ...current, status } : item,
      )
      await persistPlugins(next)
      current.status = status
      if (PluginsCache[id]) PluginsCache[id]!.plugin.status = status
    })

  const _doUpdatePlugin = async (
    plugin: App.Plugin,
    replacement?: App.Plugin,
    installing = false,
    bulk = false,
  ) => {
    // Fetch and normalize before publishing either the installed version or its source.
    const identity = (item: App.Plugin) =>
      JSON.stringify(omitArray([item], ['disabled', 'status', 'updating', 'loading', 'running']))
    const installedIdentity = identity(plugin)
    let nextPlugin = { ...deepClone(replacement || plugin), id: plugin.id, path: plugin.path }
    if (!replacement && plugin.id.startsWith('plugin-')) {
      const candidate = pluginHub.value.find((item) => item.id === plugin.id)
      if (!candidate) throw new Error('Plugin not found. Please update the Plugin-Hub.')
      const major = (version: string) => (version || '').replace(/^v/, '').split('.')[0]
      if (major(plugin.version) !== major(candidate.version)) {
        nextPlugin = {
          ...deepClone(candidate),
          id: plugin.id,
          path: plugin.path,
          disabled: plugin.disabled,
          status: plugin.status,
        }
      } else {
        nextPlugin.version = candidate.version
      }
    }

    let code = ''
    const previous = await readOptionalText(nextPlugin.path)
    const revision = revisionOf(previous)
    const createFile = installing && nextPlugin.type === 'File' && previous === undefined
    if (nextPlugin.type === 'File') {
      if (!createFile && previous === undefined) throw new Error('Missing plugin source')
      code = previous ?? ''
    } else if (nextPlugin.type === 'Http') {
      const { status, body } = await HttpGet<string>(nextPlugin.url)
      if (status !== 200) throw new Error(`Plugin download failed (status ${status})`)
      if (typeof body !== 'string' || !body.trim()) throw new Error('Empty plugin response')
      code = body
    }
    code = normalizePluginCode(nextPlugin, code)
    if (
      nextPlugin.type === 'Http' &&
      (previous === undefined || (!installing && plugin.managedDigest === revision))
    ) {
      nextPlugin.managedDigest = revisionOf(code)
    } else {
      delete nextPlugin.managedDigest
    }
    // Run onInstall privately. It may save settings, so do not hold the mutation
    // queue while invoking it. No trigger can see this module before commit.
    const staged: PluginRuntimeCache | undefined = installing
      ? { plugin: nextPlugin, code }
      : undefined
    try {
      if (staged) {
        await runPluginEvent(plugin.id, PluginTriggerEvent.OnInstall, [], {
          allowDisabled: true,
          allowUndefined: true,
          staged,
        })
      } else {
        if (bulk && getPluginById(plugin.id)?.disabled) return false
        await disposePluginInstance(plugin.id)
      }
      return await withConfigMutation(async () => {
        const index = plugins.value.findIndex((item) => item.id === plugin.id)
        const installed = plugins.value[index]
        if (installing && installed) throw new Error('Plugin already installed')
        const current = installing ? nextPlugin : installed
        if (bulk && current?.disabled) return false
        if (!current || (!installing && identity(current) !== installedIdentity))
          throw new Error('Plugin changed during update; retry the update')
        // User state may change while downloading. Configuration overrides stay in app settings;
        // new schema defaults are merged by getPluginMetadata without discarding user values.
        nextPlugin = {
          ...nextPlugin,
          disabled: current.disabled,
          status: current.status,
          updating: current.updating,
          loading: current.loading,
          running: current.running,
        }
        const next = installing
          ? [...plugins.value, nextPlugin]
          : plugins.value.map((item, i) => (i === index ? nextPlugin : item))
        await persistPlugins(
          next,
          nextPlugin.type === 'File' && !createFile
            ? undefined
            : { path: nextPlugin.path, content: code, revision },
        )
        if (installing) plugins.value.push(nextPlugin)
        else plugins.value.splice(index, 1, nextPlugin)
        if (staged) {
          staged.plugin = nextPlugin
          PluginsCache[plugin.id] = staged
        } else upsertPluginCache(nextPlugin, code)
        return true
      })
    } catch (error) {
      if (staged?.module)
        await runPluginEvent(plugin.id, PluginTriggerEvent.OnDispose, [], {
          allowDisabled: true,
          allowUndefined: true,
          staged,
        }).catch(warnCleanup)
      throw error
    }
  }

  const savePluginSource = async (plugin: App.Plugin, code: string, revision: string) => {
    await withConfigMutation(async () => {
      const current = getPluginById(plugin.id)
      if (current?.path !== plugin.path) throw new Error('Plugin changed during editing')
      await persistPlugins(plugins.value, { path: current.path, content: code, revision })
    })
    const current = getPluginById(plugin.id)
    if (current?.path === plugin.path) await reloadPlugin(current, code)
  }

  const reloadFromDisk = async () => {
    // Lifecycle callbacks may save configuration, so never execute them while holding its lock.
    for (const plugin of plugins.value) {
      await disposePluginInstance(plugin.id).catch((error) =>
        console.warn('Failed to dispose plugin:', error),
      )
    }
    return withConfigMutation(async () => {
      const raw = await readOptionalText(PluginsFilePath)
      const parsed = parseResourceList<App.Plugin>(raw)
      if (!Array.isArray(parsed)) throw new Error('Plugins file must contain an array')
      // A missing source must not prevent managing the other installed plugins.
      const sources = await Promise.all(
        parsed.map(async (plugin) => ({
          plugin,
          code: await ReadFile(plugin.path)
            .then((code) => normalizePluginCode(plugin, code))
            .catch((error) => {
              console.warn('Failed to read plugin source:', plugin.path, error)
              return undefined
            }),
        })),
      )
      for (const plugin of plugins.value) {
        releasePluginRuntimeCache(plugin.id)
      }
      plugins.value = parsed
      resources.track(PluginsFilePath, raw)
      for (const { plugin, code } of sources) {
        upsertPluginCache(plugin, code)
      }
    })
  }

  const updatePlugin = async (id: string, replacement?: App.Plugin) => {
    const plugin = plugins.value.find((v) => v.id === id)
    if (!plugin) throw id + ' Not Found'
    try {
      plugin.updating = true
      await _doUpdatePlugin(plugin, replacement)
      return `Plugin [${plugin.name}] updated successfully.`
    } finally {
      plugin.updating = false
      const current = getPluginById(plugin.id)
      if (current) current.updating = false
    }
  }

  const updatePlugins = async () => {
    const update = async (plugin: App.Plugin) => {
      if (getPluginById(plugin.id)?.disabled) return
      const result = { ok: true, id: plugin.id, name: plugin.name, result: '' }
      try {
        plugin.updating = true
        if (!(await _doUpdatePlugin(plugin, undefined, false, true))) return
        result.result = `Plugin [${plugin.name}] updated successfully.`
      } catch (error: any) {
        result.ok = false
        result.result = `Failed to update plugin [${plugin.name}]. Reason: ${error.message || error}`
      } finally {
        plugin.updating = false
        const current = getPluginById(plugin.id)
        if (current) current.updating = false
      }
      return result
    }

    const result = await asyncPool(
      5,
      plugins.value.filter((item) => !item.disabled),
      update,
    )

    return result.flatMap((v) => (v.ok && v.value) || [])
  }

  const pluginHubLoading = ref(false)
  const findPluginInHubById = (id: string) => pluginHub.value.find((v) => v.id === id)
  const isDeprecated = (plugin: App.Plugin) => {
    if (!plugin.id.startsWith('plugin-')) return false
    return !findPluginInHubById(plugin.id)
  }
  const isDevVersion = (plugin: App.Plugin) => {
    return plugin.version.startsWith('v0')
  }
  const hasNewPluginVersion = (plugin: App.Plugin) => {
    const p = findPluginInHubById(plugin.id)
    if (!p) return false
    return p.version !== plugin.version
  }
  const updatePluginHub = async () => {
    pluginHubLoading.value = true
    try {
      const sources = appSettingsStore.app.plugins.sources.filter((source) => source.enable)
      const results = await Promise.allSettled(
        sources.map(async (source) => {
          const { body } = await Requests<string>({
            url: source.url,
            method: RequestMethod.Get,
            autoTransformBody: false,
          })
          const entries = JSON.parse(body)
          if (!Array.isArray(entries)) throw new Error('Plugin source must contain a list')
          return entries as App.Plugin[]
        }),
      )
      const successful = results.filter((result) => result.status === 'fulfilled')
      if (sources.length && !successful.length)
        throw new Error('Failed to update plugin hub sources')
      const next = successful.flatMap((result) => result.value)
      await WriteFile(PluginHubFilePath, JSON.stringify(next))
      pluginHub.value = next
    } finally {
      pluginHubLoading.value = false
    }
  }

  const getPluginById = (id: string) => plugins.value.find((v) => v.id === id)

  const getPluginCodefromCache = (id: string) => PluginsCache[id]?.code

  const onSubscribeTrigger = async (proxies: Recordable[], subscription: App.Subscription) => {
    const { fnName, observers } = triggerConfig(PluginTrigger.OnSubscribe)
    if (observers.length === 0) return proxies

    subscription = deepClone(subscription)

    for (const observer of observers) {
      const cache = PluginsCache[observer]

      if (isPluginUnavailable(cache)) continue

      proxies = await runPluginEvent(observer, fnName, [proxies, subscription])

      if (!Array.isArray(proxies)) {
        throw `${cache.plugin.name} : Wrong result`
      }
    }

    return proxies
  }

  const noParamsTrigger = async (trigger: PluginTrigger, interruptOnError = false) => {
    const config = triggerConfig(trigger)
    if (!config.fnName) return
    const { fnName, observers } = config
    if (observers.length === 0) return

    for (const observer of observers) {
      const cache = PluginsCache[observer]

      if (isPluginUnavailable(cache)) continue

      try {
        const exitCode = await runPluginEvent(observer, fnName)
        if (isNumber(exitCode) && exitCode !== cache.plugin.status) {
          cache.plugin.status = exitCode
          await updatePluginState(cache.plugin.id, cache.plugin)
        }
      } catch (error: any) {
        const msg = error.message || error
        if (interruptOnError) {
          throw msg
        }
        console.error(msg)
      }
    }
  }

  const onGenerateTrigger = async (config: Recordable, profile: App.Profile) => {
    const { fnName, observers } = triggerConfig(PluginTrigger.OnGenerate)
    if (observers.length === 0) return config

    profile = deepClone(profile)

    for (const observer of observers) {
      const cache = PluginsCache[observer]

      if (isPluginUnavailable(cache)) continue

      config = await runPluginEvent(observer, fnName, [config, profile])

      if (!config) throw `${cache.plugin.name} : Wrong result`
    }

    return config
  }

  const onBeforeCoreStartTrigger = async (params: Recordable, profile: App.Profile) => {
    const { fnName, observers } = triggerConfig(PluginTrigger.OnBeforeCoreStart)
    if (observers.length === 0) return params

    profile = deepClone(profile)

    for (const observer of observers) {
      const cache = PluginsCache[observer]

      if (isPluginUnavailable(cache)) continue

      params = await runPluginEvent(observer, fnName, [params, profile])

      if (!params) throw `${cache.plugin.name} : Wrong result`
    }

    return params
  }

  const configurationChanges = new Map<string, Promise<void>>()
  const configurePlugin = (plugin: App.Plugin, overrides: Recordable) => {
    const { id } = plugin
    const next = deepClone(overrides)
    const previous = configurationChanges.get(id) || Promise.resolve()
    const task = previous
      .catch(() => undefined)
      .then(async () => {
        const current = getPluginById(id)
        if (!current) throw new Error(id + ' Not Found')
        const defaults = Object.fromEntries(
          current.configuration.map(({ key, value }) => [key, value]),
        )
        if (!current.disabled) {
          ensurePluginRuntimeCache(current)
          const result = await runPluginEvent(
            id,
            PluginTriggerEvent.OnConfigure,
            [
              deepClone({ ...defaults, ...next }),
              deepClone({ ...defaults, ...appSettingsStore.app.pluginSettings[id] }),
            ],
            { allowUndefined: true },
          )
          if (isNumber(result) && result !== current.status) {
            await updatePluginState(id, { ...current, status: result })
          }
        }
        if (Object.keys(next).length) appSettingsStore.app.pluginSettings[id] = next
        else delete appSettingsStore.app.pluginSettings[id]
      })
      .finally(() => {
        if (configurationChanges.get(id) === task) configurationChanges.delete(id)
      })
    configurationChanges.set(id, task)
    return task
  }

  const manualTrigger = async (id: string, event: PluginTriggerEvent, ...args: any[]) => {
    const plugin = getPluginById(id)
    if (!plugin) throw id + ' Not Found'
    if (!PluginsCache[id]) {
      upsertPluginCache(plugin)
    }
    if (plugin.disabled) {
      throw `${plugin.name} is Disabled`
    }
    args = deepClone(args)
    const exitCode = await runPluginEvent(id, event, args)
    if (isNumber(exitCode) && exitCode !== plugin.status) {
      await updatePluginState(id, { ...plugin, status: exitCode })
    }
    return exitCode
  }

  return {
    plugins,
    setupPlugins,
    savePlugins,
    reloadFromDisk,
    addPlugin,
    editPlugin,
    updatePluginState,
    deletePlugin,
    updatePlugin,
    updatePlugins,
    getPluginById,
    reloadPlugin,
    savePluginSource,
    onSubscribeTrigger,
    onGenerateTrigger,
    onStartupTrigger: () => noParamsTrigger(PluginTrigger.OnStartup),
    onShutdownTrigger: () => noParamsTrigger(PluginTrigger.OnShutdown, true),
    onReadyTrigger: () => noParamsTrigger(PluginTrigger.OnReady),
    onReloadTrigger: () => noParamsTrigger(PluginTrigger.OnReload, true),
    onCoreStartedTrigger: () => noParamsTrigger(PluginTrigger.OnCoreStarted),
    onCoreStoppedTrigger: () => noParamsTrigger(PluginTrigger.OnCoreStopped),
    onBeforeCoreStopTrigger: () => noParamsTrigger(PluginTrigger.OnBeforeCoreStop, true),
    onBeforeCoreStartTrigger,
    configurePlugin,
    manualTrigger,
    getPluginCodefromCache,
    getPluginMetadata,

    pluginHub,
    pluginHubLoading,
    updatePluginHub,
    hasNewPluginVersion,
    findPluginInHubById,
    isDeprecated,
    isDevVersion,
  }
})
