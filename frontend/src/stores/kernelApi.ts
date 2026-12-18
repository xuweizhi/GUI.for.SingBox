import { defineStore } from 'pinia'
import { computed, ref, shallowRef, watch } from 'vue'

import { GetRuntimeStatus } from '@/bridge/browser/go/bridge/App'

import {
  getProxies,
  getConfigs,
  setConfigs,
  onLogs,
  onMemory,
  onConnections,
  onTraffic,
  initWebsocket,
  destroyWebsocket,
  probeApiAvailability,
} from '@/api/kernel'
import { setRuntimeController } from '@/api/runtimeController'
import {
  ApplyCoreCandidate,
  DiscardSelectionPreview,
  CoreApplySnapshot,
  FindOwnedCore,
  StopOwnedCore,
  ReadCoreLog,
  Exec,
  ExecBackground,
  AbsolutePath,
  FileExists,
  ReadFile,
  RemoveFile,
  WriteFile,
} from '@/bridge'
import { ProfilesFilePath, UserFilePath } from '@/constant/app'
import {
  CoreApplyJournal,
  CoreConfigFilePath,
  CoreConfigStagedFilePath,
  CorePidFilePath,
  CoreWorkingDirectory,
  getCoreLogFilePath,
} from '@/constant/kernel'
import { DefaultInboundMixed } from '@/constant/profile'
import { Branch, PluginTrigger } from '@/enums/app'
import { Inbound, RulesetType, TunStack } from '@/enums/kernel'
import i18n from '@/lang'
import {
  useAppSettingsStore,
  useProfilesStore,
  useLogsStore,
  usePluginsStore,
  useSubscribesStore,
  useRulesetsStore,
  useNodeGroupsStore,
} from '@/stores'
import {
  getProxyProfileOptionsFromRuntime,
  resolveRuntimeInboundState,
} from '@/stores/kernelApiRuntime'
import {
  generateConfigFile,
  getKernelFileName,
  restoreProfile,
  deepClone,
  getKernelRuntimeArgs,
  getKernelRuntimeEnv,
  eventBus,
  sleep,
} from '@/utils'
import { explainCoreConfigCheckError } from '@/utils/coreConfigValidation'
import { profileUsesSubscription, getNodeGroupDependencies } from '@/utils/nodeGroup'
import {
  legacyNodeKeys,
  makeNodeCatalog,
  outboundGraph,
  profileFingerprint,
  profileNodeKey,
  readNodeCatalog,
  type NodeCatalog,
} from '@/utils/nodePreferences'
import { validateFinalRulesets } from '@/utils/rulesetReferences'
import { isPendingVersion } from '@/utils/subscriptionDiff'

import type { CoreApiConfig, CoreApiProxy } from '@/types/kernel'

import { useResourceVersions } from './resourceVersions'
import { patchRuntimeDocument } from './runtimeDocument'

const CORE_START_TIMEOUT = 30_000

export type ProxyType = 'mixed' | 'http' | 'socks'
export type ProxyEndpoint = {
  schema: 'http' | 'socks5'
  host: string
  port: number
  username: string
  password: string
  proxyType: ProxyType
}

export const useKernelApiStore = defineStore('kernelApi', () => {
  const logsStore = useLogsStore()
  const pluginsStore = usePluginsStore()
  const profilesStore = useProfilesStore()
  const subscribesStore = useSubscribesStore()
  const rulesetsStore = useRulesetsStore()
  const nodeGroupsStore = useNodeGroupsStore()
  const appSettingsStore = useAppSettingsStore()
  const resources = useResourceVersions()
  const loadedRevisions = () => ({
    ...resources.versions,
    [ProfilesFilePath]: profilesStore.getRevision(),
    [UserFilePath]: appSettingsStore.getRevision(),
  })

  /** RESTful API */
  const config = ref<CoreApiConfig>({
    port: 0,
    'mixed-port': 0,
    'socks-port': 0,
    'interface-name': '',
    'allow-lan': false,
    mode: '',
    tun: {
      enable: false,
      stack: '',
      device: '',
    },
  })

  let runtimeProfile: App.Profile | undefined
  let installedText = ''
  const controllerError = ref(false)
  const clearInstalled = () => {
    runtimeProfile = undefined
    installedText = ''
    controllerError.value = false
    setRuntimeController()
  }

  const proxies = ref<Record<string, CoreApiProxy>>({})

  // Only keep edges from the installed configuration, independent of draft profiles.
  const nodeDetours = shallowRef(new Map<string, string>())
  const catalogPath = CoreWorkingDirectory + '/node-identities.json'
  const nodeCatalog = shallowRef<NodeCatalog>()
  const nodeKeys = computed(() =>
    nodeCatalog.value
      ? new Map(nodeCatalog.value.nodes)
      : legacyNodeKeys(profilesStore.currentProfile, subscribesStore.subscribes),
  )
  const getNodePreferenceKey = (tag: string) =>
    nodeKeys.value.get(tag) ||
    profileNodeKey(
      nodeCatalog.value?.profileId ?? profilesStore.currentProfile?.id ?? '',
      'tag',
      tag,
    )

  const readInstalled = async (force = false) => {
    if (!force && runtimeProfile && installedText) return
    const revision = refreshRevision
    const txt = await ReadFile(CoreConfigFilePath)
    const catalogText = await ReadFile(catalogPath).catch(() => '')
    if (revision !== refreshRevision) return
    const installed = JSON.parse(txt)
    installedText = txt
    setRuntimeController(installed)
    nodeCatalog.value = readNodeCatalog(txt, catalogText)
    const detours = new Map<string, string>()
    for (const node of [...(installed.outbounds ?? []), ...(installed.endpoints ?? [])]) {
      if (node.tag && node.detour) detours.set(node.tag, node.detour)
    }
    nodeDetours.value = detours
    const restored = restoreProfile(installed)
    const profile = profilesStore.currentProfile
    restored.id = nodeCatalog.value?.profileId ?? profile?.id ?? restored.id
    if (profile && profile.id === restored.id) {
      for (const item of profile.inbounds) {
        const runtime = restored.inbounds.find((v) => v.tag === item.tag && v.type === item.type)
        if (runtime) runtime.id = item.id
        else restored.inbounds.push({ ...deepClone(item), enable: false })
      }
    }
    runtimeProfile = restored
  }

  const refreshConfig = async () => {
    const revision = refreshRevision
    await readInstalled()
    if (!runtimeProfile || revision !== refreshRevision) return
    const _config = await getConfigs()
    if (revision !== refreshRevision) return
    controllerError.value = false
    // sing-box can return "Rule" when default_mode is omitted. Keep custom mode names intact.
    const mode = _config.mode?.toLowerCase()
    config.value = {
      ..._config,
      mode: mode === 'rule' || mode === 'global' || mode === 'direct' ? mode : _config.mode,
      tun: config.value.tun,
    }
    const runtimeInboundState = resolveRuntimeInboundState(runtimeProfile.inbounds)
    config.value['mixed-port'] = runtimeInboundState.mixedPort
    config.value['port'] = runtimeInboundState.httpPort
    config.value['socks-port'] = runtimeInboundState.socksPort
    config.value['allow-lan'] = runtimeInboundState.allowLan

    config.value.tun.enable = runtimeInboundState.tunEnable
    config.value.tun.device = runtimeInboundState.tunDevice
    config.value.tun.stack = runtimeInboundState.tunStack
    config.value['interface-name'] = runtimeProfile.route.default_interface
  }

  const resetConfig = () => {
    config.value.port = 0
    config.value['socks-port'] = 0
    config.value['mixed-port'] = 0
    config.value['interface-name'] = ''
    config.value['allow-lan'] = false
    config.value.mode = ''
    config.value.tun.enable = false
    config.value.tun.stack = ''
    config.value.tun.device = ''
  }

  const updateConfig = async (field: string, value: any) => {
    if (field === 'mode') {
      await setConfigs({ mode: value })
      await refreshConfig()
      return
    }

    const patchInbound = () => {
      if (!runtimeProfile) return
      const inbound = runtimeProfile.inbounds.find(
        (v) =>
          (v.type === Inbound.Mixed && v.mixed?.listen.listen_port) ||
          (v.type === Inbound.Http && v.http?.listen.listen_port) ||
          (v.type === Inbound.Socks && v.socks?.listen.listen_port),
      )
      if (!inbound) {
        throw 'home.overview.needPort'
      }
      inbound.enable = true
    }

    const patchInboundPort = (type: 'mixed' | 'socks' | 'http', port: number) => {
      if (!runtimeProfile) return
      let inbound = runtimeProfile.inbounds.find((v) => v.type === type)
      if (inbound) {
        inbound[type]!.listen.listen_port = port
      } else {
        const _type = DefaultInboundMixed()!
        _type.listen.listen_port = port
        inbound = {
          id: type + '-in',
          tag: type + '-in',
          type: type,
          enable: true,
          [type]: _type,
        }
        runtimeProfile.inbounds.push(inbound)
      }
      inbound.enable = port !== 0
    }

    const patchInboundAddress = (allowLan: boolean) => {
      if (!runtimeProfile) return
      runtimeProfile.inbounds.forEach((inbound) => {
        if (inbound.type === Inbound.Tun) return
        inbound[inbound.type]!.listen.listen = allowLan ? '0.0.0.0' : '127.0.0.1'
      })
    }

    const patchInboundTun = (options: { enable: boolean; stack: string; device: string }) => {
      if (!runtimeProfile) return
      const inbound = runtimeProfile.inbounds.find((v) => v.type === Inbound.Tun)
      if (!inbound) throw 'home.overview.needTun'
      options = { ...config.value.tun, ...options }
      inbound.enable = options.enable
      inbound.tun!.stack = (options.stack || TunStack.Mixed) as App.TunStack
      inbound.tun!.interface_name = options.device || ''
    }

    const fieldHandlerMap: Recordable<() => void> = {
      inbound: () => patchInbound(),
      http: () => patchInboundPort(Inbound.Http, value),
      socks: () => patchInboundPort(Inbound.Socks, value),
      mixed: () => patchInboundPort(Inbound.Mixed, value),
      'allow-lan': () => patchInboundAddress(value),
      tun: () => patchInboundTun(value),
      'tun-stack': () => patchInboundTun(value),
      'tun-device': () => patchInboundTun(value),
      'interface-name': () => {
        if (!runtimeProfile) return
        runtimeProfile.route.default_interface = value.interface_name || ''
        runtimeProfile.route.auto_detect_interface = !value.interface_name
      },
    }

    assertCoreIdle()
    const previous = runtimeProfile
    if (!previous || !installedText) throw new Error('Installed configuration is unavailable')
    const pid = corePid.value
    runtimeProfile = deepClone(previous)
    try {
      fieldHandlerMap[field]?.()
      await applyCore({ keepRuntimeProfile: true, previous })
    } catch (error) {
      if (corePid.value === pid) runtimeProfile = previous
      throw error
    }
  }

  const refreshProviderProxies = async () => {
    const revision = refreshRevision
    const { proxies: b } = await getProxies()
    if (revision === refreshRevision) proxies.value = b
  }

  /* Bridge API */
  const corePid = ref(-1)
  const running = ref(false)
  const starting = ref(false)
  const stopping = ref(false)
  const restarting = ref(false)
  const needRestart = ref(false)
  const selectionPending = ref(false)
  let startSelection: string | undefined
  let pendingAtDisconnect = false
  const coreStateLoading = ref(true)
  let processGeneration = 0
  let applyingCandidate = false
  let sessionRevision = 0
  let refreshRevision = 0
  type StartedCore = { pid: number; generation: number; exited: () => boolean }
  let stopTransition: { generation: number; promise: Promise<void> } | undefined

  onLogs((data) => logsStore.recordKernelApiLog(data))

  const refreshKernelLogs = async (reload = false) => {
    const revision = sessionRevision
    const logs = await ReadCoreLog().catch(() => '')
    if (revision === sessionRevision) logsStore.hydrateKernelLogs(logs, reload)
  }

  const findOwnedCore = () => {
    const branch = appSettingsStore.app.kernel.branch
    return FindOwnedCore(branch, getKernelRuntimeArgs(branch === Branch.Alpha))
  }

  const detachCore = () => {
    ++processGeneration
    ++sessionRevision
    pendingAtDisconnect = false
    ++refreshRevision
    needRestart.value = false
    selectionPending.value = false
    startSelection = undefined
    destroyWebsocket()
    running.value = false
    corePid.value = -1
    coreStateLoading.value = false
    clearInstalled()
    nodeCatalog.value = undefined
    nodeDetours.value = new Map()
    proxies.value = {}
    resetConfig()
  }
  const hasPendingSubscriptions = () => {
    const catalog = nodeCatalog.value
    const saved = profilesStore.currentProfile
    return (
      !!installedText &&
      !!saved &&
      (!catalog || catalog.profileId === saved.id) &&
      subscribesStore.subscribes.some(
        (sub) =>
          isPendingVersion(sub.lastDiff, catalog?.subscriptionVersions?.[sub.id]) &&
          profileUsesSubscription(saved, sub.id, nodeGroupsStore.nodeGroups),
      )
    )
  }

  const attachCore = async (pid: number, preservePending = false): Promise<void> => {
    const generation = processGeneration
    const pending = preservePending && (needRestart.value || pendingAtDisconnect)
    clearInstalled()
    try {
      await readInstalled()
      if (generation !== processGeneration) return
      await Promise.all([refreshConfig(), refreshProviderProxies()])
      if (generation !== processGeneration) return
      initWebsocket(checkDisconnectedCore)
    } catch (error) {
      if (generation !== processGeneration) return
      // A controller failure does not imply process exit. A second launch
      // would overwrite the configuration of a still running service.
      const live = await findOwnedCore().catch(() => pid)
      if (generation !== processGeneration) return
      if (live <= 0) {
        await onCoreStopped(generation)
        return
      }
      if (live !== pid) return attachCore(live, true)
      controllerError.value = true
      logsStore.recordKernelLog('Core controller unavailable: ' + String(error))
    }
    corePid.value = pid
    running.value = true
    const catalog = nodeCatalog.value
    const saved = profilesStore.currentProfile
    const subscriptionPending = hasPendingSubscriptions()
    selectionPending.value = subscriptionPending
    const changed =
      catalog &&
      (catalog.pending ||
        catalog.profileId !== saved?.id ||
        (catalog.profileDigest && saved && catalog.profileDigest !== profileFingerprint(saved)))
    if (pending || changed || subscriptionPending) markPending()
    else needRestart.value = false
    pendingAtDisconnect = false
  }

  const initCoreState = async () => {
    const generation = processGeneration
    const session = sessionRevision
    coreStateLoading.value = true
    try {
      await refreshKernelLogs()
      if (generation !== processGeneration) return
      const pid = await findOwnedCore()
      if (generation !== processGeneration) return
      if (pid > 0) await attachCore(pid)
      else if (
        appSettingsStore.app.autoStartKernel &&
        !(await FileExists(CoreApplyJournal)) &&
        !(await FileExists('data/.core-upgrade/pending.json')) &&
        !(await GetRuntimeStatus().catch(() => undefined))?.recoveredUpgrade
      ) {
        if (generation === processGeneration) await startCore()
      }
    } finally {
      if (session === sessionRevision) coreStateLoading.value = false
    }
  }

  const runCoreProcess = async (
    isAlpha: boolean,
    generation: number,
    candidate: Candidate,
    onSpawn: (process: StartedCore) => void,
  ) => {
    let stopped = false
    if (generation !== processGeneration) throw new Error('Core startup cancelled')
    const pid = await ExecBackground(
      CoreWorkingDirectory + '/' + getKernelFileName(isAlpha),
      getKernelRuntimeArgs(isAlpha),
      undefined,
      async (end) => {
        stopped = true
        if (generation !== processGeneration || applyingCandidate) return
        const logs = await ReadCoreLog().catch((err) => String(err))
        if (generation !== processGeneration || applyingCandidate) return
        logsStore.hydrateKernelLogs(logs)
        end && logsStore.recordKernelLog(end)
        await onCoreStopped(generation)
      },
      {
        Candidate: {
          operation: candidate.path.slice(CoreConfigStagedFilePath.length + 1),
          catalog: candidate.catalog,
          revisions: candidate.revisions,
        },
        PidFile: CorePidFilePath,
        LogFile: getCoreLogFilePath(),
        Env: getKernelRuntimeEnv(isAlpha),
      },
    )
    const process = { pid, generation, exited: () => stopped }
    onSpawn(process)
    const deadline = Date.now() + CORE_START_TIMEOUT
    while (true) {
      if (stopped) throw 'Startup failed. Check logs for details.'
      const ok = await probeApiAvailability().catch(() => false)
      if (stopped || generation !== processGeneration)
        throw 'Startup failed. Check logs for details.'
      if (ok) break
      if (Date.now() >= deadline) {
        throw 'Core startup timed out after 30 seconds. Check logs for details.'
      }
      await sleep(500)
    }
    return process
  }

  const onCoreStarted = async (process: StartedCore) => {
    const { pid, generation, exited } = process
    if (exited() || generation !== processGeneration)
      throw new Error('Core exited before startup completed')
    corePid.value = pid
    running.value = true
    pendingAtDisconnect = false
    needRestart.value = false

    initWebsocket(checkDisconnectedCore)
    await Promise.all([refreshConfig(), refreshProviderProxies()])
    if (exited() || generation !== processGeneration)
      throw new Error('Core exited before startup completed')

    await pluginsStore.onCoreStartedTrigger()
    if (exited() || generation !== processGeneration)
      throw new Error('Core exited before startup completed')
  }

  const onCoreStopped = (generation = processGeneration): Promise<void> => {
    if (generation !== processGeneration) return Promise.resolve()
    if (stopTransition?.generation === generation) return stopTransition.promise
    const promise = Promise.resolve().then(async () => {
      if (generation !== processGeneration) return
      ++refreshRevision
      proxies.value = {}
      nodeDetours.value = new Map()
      corePid.value = -1
      running.value = false
      clearInstalled()
      pendingAtDisconnect = !stopping.value && needRestart.value
      needRestart.value = false
      destroyWebsocket()
      resetConfig()
      await pluginsStore.onCoreStoppedTrigger()
    })
    stopTransition = { generation, promise }
    return promise
  }

  // Server-side restarts do not own a UI ExecBackground callback. Confirm a
  // disconnect against the managed process, and ignore late checks after a switch.
  const reconcileCore = async () => {
    if (!running.value) return
    const generation = processGeneration
    const pid = await findOwnedCore().catch(() => undefined)
    if (pid === undefined || generation !== processGeneration || !running.value) return
    if (pid <= 0) {
      await onCoreStopped(generation)
    } else if (pid !== corePid.value) {
      ++processGeneration
      ++refreshRevision
      destroyWebsocket()
      await attachCore(pid, true)
    }
  }
  const checkDisconnectedCore = () => {
    if (starting.value || stopping.value || restarting.value) return
    void reconcileCore().catch((error) => logsStore.recordKernelLog(String(error)))
  }

  const hasLifecycleHooks = () =>
    pluginsStore.plugins?.some(
      (plugin) =>
        !plugin.disabled &&
        plugin.triggers.some((trigger) =>
          [
            PluginTrigger.OnBeforeCoreStart,
            PluginTrigger.OnBeforeCoreStop,
            PluginTrigger.OnCoreStopped,
            PluginTrigger.OnCoreStarted,
          ].includes(trigger as PluginTrigger),
        ),
    )
  const configurationVersion = () =>
    JSON.stringify(
      [
        appSettingsStore.app.kernel,
        profilesStore.currentProfile,
        nodeGroupsStore.nodeGroups,
        subscribesStore.subscribes,
        rulesetsStore.rulesets,
        pluginsStore.plugins,
        appSettingsStore.app.pluginSettings,
      ],
      (key, value) => (key === 'updating' ? undefined : value),
    )
  const prepareCore = async (
    generation: number,
    _profile?: App.Profile,
    previous?: App.Profile,
  ) => {
    await appSettingsStore.flushSettings()
    const revisions = loadedRevisions()
    const version = configurationVersion()
    const path =
      CoreConfigStagedFilePath +
      '-' +
      Array.from(crypto.getRandomValues(new Uint32Array(4))).join('-')
    const { profile: profileID, branch } = appSettingsStore.app.kernel
    const profile = _profile || profilesStore.getProfileById(profileID)
    if (!profile) throw 'Choose a profile first'

    const isAlpha = branch === Branch.Alpha
    const coreFilePath = `${CoreWorkingDirectory}/${getKernelFileName(isAlpha)}`

    let stagedConfig: unknown
    try {
      const beforeWrite = async (config: Recordable) => {
        const processed = await pluginsStore.onBeforeCoreStartTrigger(config, profile)
        stagedConfig = processed
        return processed
      }
      let catalog: NodeCatalog | undefined
      if (previous) {
        const config = patchRuntimeDocument(installedText, previous, profile)
        const processed = await beforeWrite(config)
        validateFinalRulesets(processed)
        const text = JSON.stringify(processed, null, 2)
        const old = nodeCatalog.value
        const keys = new Map<string, string>()
        for (const node of [...(processed.outbounds ?? []), ...(processed.endpoints ?? [])]) {
          const key = nodeKeys.value.get(node.tag)
          if (key) keys.set(node.tag, key)
        }
        const sameGraph = outboundGraph(JSON.parse(installedText)) === outboundGraph(processed)
        catalog = {
          ...old,
          ...(!sameGraph
            ? {
                selectionVersion: 0,
                selectors: undefined,
                selectorMembers: undefined,
                runtimeDefaults: undefined,
                runtimeDefaultKeys: undefined,
                selectionBaseDigest: undefined,
                retiredTags: undefined,
              }
            : {}),
          ...makeNodeCatalog(text, old?.profileId || profile.id, keys),
          pending: old?.pending || needRestart.value,
        }
        await WriteFile(path, text, { ExpectedSHA256: 'missing' })
      } else {
        catalog = await generateConfigFile(deepClone(profile), beforeWrite, path)
      }
      await Exec(
        coreFilePath,
        [
          'check',
          '--disable-color',
          '-c',
          await AbsolutePath(path),
          '-D',
          await AbsolutePath(CoreWorkingDirectory),
        ],
        {
          Env: getKernelRuntimeEnv(isAlpha),
          WorkingDirectory: CoreWorkingDirectory,
        },
      ).catch((error) => {
        throw explainCoreConfigCheckError(error, stagedConfig)
      })
      if (generation !== processGeneration) throw new Error('Core startup cancelled')

      if (version !== configurationVersion())
        throw new Error('Configuration changed during validation. Retry the update.')
      if (catalog && !readNodeCatalog(await ReadFile(path), JSON.stringify(catalog)))
        throw new Error('Staged configuration changed')
      const verified: NodeCatalog | undefined =
        catalog && !_profile
          ? {
              ...catalog,
              subscriptionDependencies: subscribesStore.subscribes
                .filter((s) => profileUsesSubscription(profile, s.id, nodeGroupsStore.nodeGroups))
                .map((s) => s.id),
              subscriptionVersions: Object.fromEntries(
                subscribesStore.subscribes
                  .filter((s) => s.lastDiff?.version)
                  .map((s) => [s.id, s.lastDiff!.version]),
              ),
            }
          : catalog
      return {
        path,
        catalog: verified,
        isAlpha,
        version,
        revisions,
        controllerConfig: stagedConfig as Recordable,
      }
    } catch (error) {
      await RemoveFile(path).catch(() => undefined)
      throw error
    }
  }
  type Candidate = Awaited<ReturnType<typeof prepareCore>>

  const doStartCore = async (_profile?: App.Profile) => {
    if (running.value) throw 'The core is already running'
    if (starting.value) throw 'The core is already starting'
    starting.value = true
    const generation = ++processGeneration
    ++refreshRevision
    let startedProcess: StartedCore | undefined
    try {
      const owned = await findOwnedCore()
      if (generation !== processGeneration) throw new Error('Core startup cancelled')
      if (owned > 0) {
        await attachCore(owned)
        return
      }
      clearInstalled()
      if (await probeApiAvailability().catch(() => false))
        throw new Error('The controller belongs to another process')

      logsStore.clearKernelLog()
      const candidate = await prepareCore(generation, _profile)
      const { path, catalog, isAlpha } = candidate
      try {
        if (generation !== processGeneration) throw new Error('Core startup cancelled')
        if (!catalog) throw new Error('Missing candidate catalog')
        if (
          (await FileExists(CoreApplyJournal)) ||
          (await FileExists('data/.core-upgrade/pending.json'))
        )
          throw new Error('Unfinished core recovery. Verify the runtime files before starting.')
        if (generation !== processGeneration) throw new Error('Core startup cancelled')
        setRuntimeController(candidate.controllerConfig)
        startedProcess = await runCoreProcess(isAlpha, generation, candidate, (process) => {
          startedProcess = process
        })
      } finally {
        await RemoveFile(path).catch(() => undefined)
      }
      await onCoreStarted(startedProcess)
    } catch (error) {
      if (generation === processGeneration && !running.value) clearInstalled()
      if (startedProcess && startedProcess.generation === processGeneration) {
        let cleanupError: unknown
        if (!startedProcess.exited()) {
          await StopOwnedCore(startedProcess.pid, 3).catch((failure) => {
            cleanupError = failure
          })
        }
        await onCoreStopped(startedProcess.generation)
        if (cleanupError && !startedProcess.exited())
          throw new Error(
            `${String(error)}; failed to stop core after startup failure: ${String(cleanupError)}`,
            { cause: error },
          )
      }
      throw error
    } finally {
      starting.value = false
    }
  }

  const doStopCore = async () => {
    if (!running.value) throw 'The core is not running'

    stopping.value = true
    try {
      await pluginsStore.onBeforeCoreStopTrigger()
      const generation = processGeneration
      const pid = corePid.value > 0 ? corePid.value : await findOwnedCore()
      try {
        await StopOwnedCore(pid)
      } catch (error) {
        await reconcileCore()
        throw error
      }
      await onCoreStopped(generation)
    } finally {
      stopping.value = false
    }
  }

  const assertCoreIdle = () => {
    if (starting.value || stopping.value || restarting.value)
      throw new Error('A core operation is already in progress')
  }
  const startCore = async (profile?: App.Profile) => {
    assertCoreIdle()
    await doStartCore(profile)
  }
  const stopCore = async () => {
    assertCoreIdle()
    await doStopCore()
  }
  const restartCore = async (
    cleanupTask?: () => Promise<any>,
    keepRuntimeProfile = false,
    maintenance = false,
  ) => {
    await applyCore({ cleanupTask, keepRuntimeProfile, maintenance })
  }

  const applyCore = async ({
    cleanupTask,
    keepRuntimeProfile = false,
    maintenance = false,
    automatic = false,
    previous,
  }: {
    cleanupTask?: () => Promise<any>
    keepRuntimeProfile?: boolean
    previous?: App.Profile
    maintenance?: boolean
    automatic?: boolean
  }) => {
    assertCoreIdle()
    restarting.value = true
    const session = sessionRevision
    const generation = processGeneration
    const profile = keepRuntimeProfile ? runtimeProfile : undefined
    let candidate: Candidate | undefined
    let preview: { operation: string; token: string } | undefined
    try {
      // Maintenance actions may replace the executable. They validate after cleanup.
      if (!maintenance && !cleanupTask) {
        if (!running.value) throw new Error('The core is not running')
        const pid = corePid.value
        const hooks = hasLifecycleHooks()
        await appSettingsStore.flushSettings()
        const snapshot = await CoreApplySnapshot().catch(async (error) => {
          if (session === sessionRevision) await reconcileCore()
          throw error
        })
        if (pid > 0 && snapshot.pid !== pid)
          throw new Error('Core process changed. Refresh before applying.')
        if (keepRuntimeProfile && !installedText)
          throw new Error('Installed configuration is unavailable')
        candidate = await prepareCore(
          generation,
          profile,
          keepRuntimeProfile ? previous || profile : undefined,
        )
        if (hooks) await pluginsStore.onBeforeCoreStopTrigger()
        const owned = await findOwnedCore()
        if (
          owned <= 0 ||
          (pid > 0 && owned !== pid) ||
          generation !== processGeneration ||
          session !== sessionRevision ||
          !running.value ||
          candidate.version !== configurationVersion()
        )
          throw new Error('Core or configuration changed during validation')
        if (!candidate.catalog) throw new Error('Missing candidate catalog')
        // The server owns the transition. Keep the current process's exit
        // callback valid if the candidate leaves the process in place.
        applyingCandidate = true
        ++refreshRevision
        const operation = candidate.path.slice(CoreConfigStagedFilePath.length + 1)
        const prepared = candidate
        const catalog = candidate.catalog
        const protection =
          !keepRuntimeProfile &&
          selectionPending.value &&
          (!nodeCatalog.value || catalog.profileId === nodeCatalog.value.profileId)
        const apply = (approval?: import('@/bridge/browser/go/bridge/App').SelectionApproval) =>
          ApplyCoreCandidate(
            snapshot,
            operation,
            catalog.profileId,
            catalog,
            automatic,
            keepRuntimeProfile ? undefined : prepared.revisions,
            {
              subscription: protection,
              startSelection: automatic && protection ? startSelection : undefined,
              approval,
            },
          )
        const result = await (async () => {
          const response = await apply()
          if (response.state !== 'pending' || automatic || !response.review) return response
          preview = { operation, token: response.review.token }
          const { reviewSelections } = await import('@/utils/selectionReview')
          const approval = await reviewSelections(response.review)
          if (!approval) return response
          if (
            session !== sessionRevision ||
            generation !== processGeneration ||
            prepared.version !== configurationVersion()
          )
            throw new Error('Configuration changed during validation')
          return apply(approval)
        })()
          .finally(() => {
            applyingCandidate = false
          })
          .catch(async (error) => {
            if (session === sessionRevision) await reconcileCore()
            const code = error instanceof Error ? error.message : String(error)
            if (['selectionUnknown', 'selectionChanged', 'approvalExpired'].includes(code))
              throw new Error(i18n.global.t('subscribes.apply.' + code))
            throw error
          })
        if (session !== sessionRevision) return
        if (result.state === 'pending') {
          selectionPending.value = true
          markPending()
          return
        }
        if (!keepRuntimeProfile) {
          selectionPending.value = false
          startSelection = undefined
        }
        clearInstalled()
        if (result.state === 'unchanged') {
          await refreshConfig()
          if (
            !keepRuntimeProfile &&
            session === sessionRevision &&
            candidate.version === configurationVersion()
          )
            needRestart.value = false
          return result.state
        }
        ++processGeneration
        destroyWebsocket()
        if (hooks) await pluginsStore.onCoreStoppedTrigger()
        if (session !== sessionRevision) return
        await attachCore(result.pid, keepRuntimeProfile)
        if (hooks && running.value && session === sessionRevision)
          await pluginsStore.onCoreStartedTrigger()
        if (result.state === 'restored') {
          if (!keepRuntimeProfile) markPending()
          throw new Error('Core startup failed. The previous configuration was restored.')
        }
        if (candidate.version !== configurationVersion()) markPending()
        if (result.state === 'applied') return result.state
        return
      }
      await doStopCore()
      if (session !== sessionRevision) return
      await cleanupTask?.()
      if (session !== sessionRevision) return
      await doStartCore(profile)
    } catch (error) {
      if (
        session === sessionRevision &&
        running.value &&
        !maintenance &&
        !cleanupTask &&
        !keepRuntimeProfile
      )
        markPending()
      throw error
    } finally {
      if (preview) {
        await DiscardSelectionPreview(preview.operation, preview.token).catch(() => undefined)
      } else if (candidate) await RemoveFile(candidate.path).catch(() => undefined)
      restarting.value = false
    }
  }

  const getProxyProfileOptions = (proxyType: ProxyType) => {
    return getProxyProfileOptionsFromRuntime(runtimeProfile?.inbounds || [], proxyType)
  }

  const getProxyEndpoint = (): ProxyEndpoint | undefined => {
    const { port, 'socks-port': socksPort, 'mixed-port': mixedPort } = config.value
    let targetPort = 0
    let proxyType: ProxyType | undefined

    if (mixedPort) {
      targetPort = mixedPort
      proxyType = 'mixed'
    } else if (port) {
      targetPort = port
      proxyType = 'http'
    } else if (socksPort) {
      targetPort = socksPort
      proxyType = 'socks'
    } else {
      return undefined
    }

    const { host, username, password } = getProxyProfileOptions(proxyType)
    const schema = proxyType === 'socks' ? 'socks5' : 'http'

    return {
      schema,
      host,
      port: targetPort,
      username,
      password,
      proxyType,
    }
  }

  eventBus.on('profileChange', ({ id, metadataOnly, deferApply }) => {
    if (!running.value || id !== appSettingsStore.app.kernel.profile) return
    // Generation plugins can use profile metadata in the configuration.
    if (
      metadataOnly &&
      !pluginsStore.plugins?.some(
        (plugin) =>
          !plugin.disabled &&
          plugin.triggers.some(
            (trigger) =>
              trigger === PluginTrigger.OnGenerate || trigger === PluginTrigger.OnBeforeCoreStart,
          ),
      )
    )
      return
    if (deferApply) markPending()
    else needRestart.value = true
  })

  eventBus.on('nodeGroupChange', ({ id }) => {
    const profile = profilesStore.currentProfile
    if (
      running.value &&
      profile &&
      getNodeGroupDependencies(id, [profile], nodeGroupsStore.nodeGroups).length
    )
      needRestart.value = true
  })

  eventBus.on('subscriptionChange', ({ id, startSelection: stamp }) => {
    const profile = profilesStore.currentProfile
    if (
      running.value &&
      profile &&
      profileUsesSubscription(profile, id, nodeGroupsStore.nodeGroups)
    ) {
      startSelection = stamp
      selectionPending.value = true
      needRestart.value = true
    }
  })

  eventBus.on('subscriptionsChange', (change) => {
    const profile = profilesStore.currentProfile
    const ids = change?.ids || subscribesStore.subscribes.map((subscription) => subscription.id)
    if (
      running.value &&
      profile &&
      ids.some((id) => profileUsesSubscription(profile, id, nodeGroupsStore.nodeGroups))
    ) {
      selectionPending.value = true
      startSelection = change?.startSelection
      if (change?.deferApply) markPending()
      else needRestart.value = true
    }
  })

  const collectRulesetIDs = () => {
    if (!profilesStore.currentProfile) return []
    const l1 = profilesStore.currentProfile.route.rule_set.flatMap((ruleset) =>
      ruleset.type === RulesetType.Local ? ruleset.path : [],
    )
    return l1
  }

  eventBus.on('rulesetChange', ({ id }) => {
    if (running.value && profilesStore.currentProfile) {
      const inUse = profilesStore.currentProfile.route.rule_set.some(
        (ruleset) => ruleset.type === RulesetType.Local && ruleset.path === id,
      )
      if (inUse) {
        needRestart.value = true
      }
    }
  })

  eventBus.on('rulesetsChange', () => {
    if (running.value && profilesStore.currentProfile) {
      const enabledRulesets = rulesetsStore.rulesets.flatMap((v) => (v.disabled ? [] : v.id))
      const inUse = collectRulesetIDs().some((v) => enabledRulesets.includes(v))
      if (inUse) {
        needRestart.value = true
      }
    }
  })

  let suppressAutomatic = false
  const markPending = () => {
    if (!needRestart.value) {
      suppressAutomatic = true
      needRestart.value = true
    }
  }
  const syncSubscriptionApplication = async (
    application: import('@/bridge/app').SubscriptionApplication,
    changedIds: string[] = [],
  ) => {
    if (application.state === 'unchanged') {
      if (running.value && application.selection === 'preserved') {
        clearInstalled()
        await refreshConfig()
      }
      return
    }
    if (application.state === 'pending') {
      const profile = profilesStore.currentProfile
      if (
        application.reason === 'saveOnly' &&
        (!profile ||
          !changedIds.some((id) =>
            profileUsesSubscription(profile, id, nodeGroupsStore.nodeGroups),
          ))
      )
        return
      if (running.value) {
        if (
          application.reason?.startsWith('selection') ||
          changedIds.some(
            (id) => profile && profileUsesSubscription(profile, id, nodeGroupsStore.nodeGroups),
          )
        )
          selectionPending.value = true
        markPending()
      }
      return
    }
    if (restarting.value || stopping.value || starting.value) return
    const session = sessionRevision
    const pid = await findOwnedCore()
    if (session !== sessionRevision) return
    if (pid <= 0) {
      if (running.value) await onCoreStopped()
      return
    }
    ++processGeneration
    ++refreshRevision
    destroyWebsocket()
    await attachCore(pid)
    if (application.state !== 'applied') markPending()
  }
  watch(needRestart, (v) => {
    if (suppressAutomatic) {
      suppressAutomatic = false
      return
    }
    if (v && !restarting.value && appSettingsStore.app.autoRestartKernel) {
      if (hasLifecycleHooks()) {
        logsStore.recordKernelLog(
          'Automatic restart skipped. Lifecycle plugins require a manual restart.',
        )
        return
      }
      void applyCore({ automatic: true }).catch((error) => logsStore.recordKernelLog(String(error)))
    }
  })

  return {
    startCore,
    stopCore,
    restartCore,
    initCoreState,
    async syncManagedCore(checkSubscriptions = false) {
      if (starting.value || stopping.value || restarting.value) return
      const revision = sessionRevision
      const generation = processGeneration
      const pid = await findOwnedCore()
      if (revision !== sessionRevision || generation !== processGeneration) return
      if (corePid.value === pid && !controllerError.value) {
        if (checkSubscriptions && running.value && pid > 0) {
          // Saving or rebinding a catalog does not necessarily change the PID.
          const refresh = refreshRevision
          await readInstalled(true)
          if (
            revision !== sessionRevision ||
            generation !== processGeneration ||
            refresh !== refreshRevision
          )
            return
          if (hasPendingSubscriptions()) {
            selectionPending.value = true
            markPending()
          }
        }
        return
      }
      if (pid <= 0) {
        if (running.value) await onCoreStopped()
        return
      }
      ++processGeneration
      ++refreshRevision
      destroyWebsocket()
      await attachCore(pid, true)
    },
    detachCore,
    pid: corePid,
    syncSubscriptionApplication,
    async applyWorkflowChanges(pid: number, changed: string[]) {
      if (
        !running.value ||
        corePid.value !== pid ||
        !selectionPending.value ||
        !startSelection ||
        hasLifecycleHooks() ||
        !profilesStore.currentProfile ||
        !changed.some((id) =>
          profileUsesSubscription(profilesStore.currentProfile!, id, nodeGroupsStore.nodeGroups),
        )
      )
        return false
      const applied = await applyCore({ automatic: true })
      if (!running.value || selectionPending.value || needRestart.value) return false
      return applied || false
    },
    selectionPending,
    subscriptionVersion: (id: string) =>
      running.value && nodeCatalog.value?.profileId === profilesStore.currentProfile?.id
        ? nodeCatalog.value?.subscriptionVersions?.[id]
        : undefined,
    running,
    starting,
    stopping,
    restarting,
    needRestart,
    coreStateLoading,
    controllerError,
    config,
    proxies,
    getNodePreferenceKey,
    hasNodeCatalog: computed(() => !!nodeCatalog.value),
    nodeDetours,
    refreshConfig,
    updateConfig,
    refreshProviderProxies,
    refreshKernelLogs,
    getProxyEndpoint,

    onLogs,
    onMemory,
    onTraffic,
    onConnections,
  }
})
