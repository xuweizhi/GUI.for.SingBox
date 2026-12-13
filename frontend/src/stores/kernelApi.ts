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
import {
  ApplyCoreCandidate,
  CoreApplySnapshot,
  FindOwnedCore,
  StopOwnedCore,
  ReadCoreLog,
  Exec,
  ExecBackground,
  AbsolutePath,
  FileExists,
  MoveFile,
  ReadFile,
  RemoveFile,
  WriteFile,
} from '@/bridge'
import {
  CoreApplyJournal,
  CoreConfigFilePath,
  CoreConfigBackupFilePath,
  CoreConfigStagedFilePath,
  CorePidFilePath,
  CoreWorkingDirectory,
  getCoreLogFilePath,
} from '@/constant/kernel'
import { DefaultInboundMixed } from '@/constant/profile'
import { Branch, PluginTrigger } from '@/enums/app'
import { Inbound, RulesetType, TunStack } from '@/enums/kernel'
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
  replaceFileWithRollback,
} from '@/utils'
import { explainCoreConfigCheckError } from '@/utils/coreConfigValidation'
import { profileUsesSubscription, getNodeGroupDependencies } from '@/utils/nodeGroup'
import {
  legacyNodeKeys,
  profileNodeKey,
  readNodeCatalog,
  type NodeCatalog,
} from '@/utils/nodePreferences'

import type { CoreApiConfig, CoreApiProxy } from '@/types/kernel'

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

  const refreshConfig = async () => {
    const revision = refreshRevision
    const _config = await getConfigs()
    if (revision !== refreshRevision) return

    if (!runtimeProfile) {
      const txt = await ReadFile(CoreConfigFilePath)
      const catalogText = await ReadFile(catalogPath).catch(() => '')
      if (revision !== refreshRevision) return
      nodeCatalog.value = readNodeCatalog(txt, catalogText)
      const installed = JSON.parse(txt)
      const detours = new Map<string, string>()
      for (const node of [...(installed.outbounds ?? []), ...(installed.endpoints ?? [])]) {
        if (node.tag && node.detour) detours.set(node.tag, node.detour)
      }
      nodeDetours.value = detours
      runtimeProfile = restoreProfile(installed)
      const profile = profilesStore.currentProfile
      if (profile) {
        const _profile = deepClone(profile)
        _profile.inbounds.forEach((inbound) => {
          const runtimeInbound = runtimeProfile?.inbounds.find((v) => v.tag === inbound.tag)
          if (runtimeInbound) {
            runtimeInbound.id = inbound.id
          } else {
            inbound.enable = false
            runtimeProfile?.inbounds.push(inbound)
          }
        })
        runtimeProfile.id = _profile.id
        runtimeProfile.preset = _profile.preset
        runtimeProfile.primary_proxy_outbound = _profile.primary_proxy_outbound
        runtimeProfile.outbounds = _profile.outbounds
        runtimeProfile.native = _profile.native
        runtimeProfile.experimental = _profile.experimental
        runtimeProfile.dns = _profile.dns
        runtimeProfile.route = _profile.route
        runtimeProfile.mixin = _profile.mixin
        runtimeProfile.script = _profile.script
      }
    }

    if (revision !== refreshRevision) return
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
    if (runtimeProfile) runtimeProfile = deepClone(runtimeProfile)
    try {
      fieldHandlerMap[field]?.()
      await restartCore(undefined, true)
    } catch (error) {
      runtimeProfile = previous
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
    destroyWebsocket()
    running.value = false
    corePid.value = -1
    coreStateLoading.value = false
    runtimeProfile = undefined
    nodeCatalog.value = undefined
    nodeDetours.value = new Map()
    proxies.value = {}
    resetConfig()
  }
  const attachCore = async (pid: number, preservePending = false) => {
    const generation = processGeneration
    try {
      await Promise.all([refreshConfig(), refreshProviderProxies()])
      if (generation !== processGeneration) return
      initWebsocket(checkDisconnectedCore)
      corePid.value = pid
      running.value = true
      // Replacing a binary does not apply any pending profile edits. The old
      // process may have reported its exit before the replacement was ready.
      if (!preservePending) needRestart.value = false
      else if (pendingAtDisconnect) markPending()
      pendingAtDisconnect = false
    } catch (error) {
      if (generation === processGeneration) detachCore()
      throw error
    }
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
      runtimeProfile = undefined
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
  const prepareCore = async (generation: number, _profile?: App.Profile) => {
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
      const catalog = await generateConfigFile(
        deepClone(profile),
        async (config) => {
          stagedConfig = await pluginsStore.onBeforeCoreStartTrigger(config, profile)
          return stagedConfig
        },
        path,
      )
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
              subscriptionVersions: Object.fromEntries(
                subscribesStore.subscribes
                  .filter((s) => s.lastDiff?.version)
                  .map((s) => [s.id, s.lastDiff!.version]),
              ),
            }
          : catalog
      return { path, catalog: verified, isAlpha, version }
    } catch (error) {
      await RemoveFile(path).catch(() => undefined)
      throw error
    }
  }
  type Candidate = Awaited<ReturnType<typeof prepareCore>>

  const doStartCore = async (_profile?: App.Profile, candidate?: Candidate) => {
    if (running.value) throw 'The core is already running'
    if (starting.value) throw 'The core is already starting'
    starting.value = true
    const generation = ++processGeneration
    ++refreshRevision
    let startedProcess: StartedCore | undefined
    try {
      if (await probeApiAvailability().catch(() => false)) {
        const pid = await findOwnedCore()
        if (generation !== processGeneration) throw new Error('Core startup cancelled')
        if (pid <= 0) throw new Error('The controller belongs to another process')
        await attachCore(pid)
        return
      }

      logsStore.clearKernelLog()

      if (!_profile) runtimeProfile = undefined
      const { path, catalog, isAlpha } = candidate ?? (await prepareCore(generation, _profile))
      try {
        if (generation !== processGeneration) throw new Error('Core startup cancelled')
        if (
          (await FileExists(CoreApplyJournal)) ||
          (await FileExists('data/.core-upgrade/pending.json'))
        )
          throw new Error('Unfinished core recovery. Verify the runtime files before starting.')
        if (generation !== processGeneration) throw new Error('Core startup cancelled')
        await replaceFileWithRollback(
          {
            activePath: CoreConfigFilePath,
            replacementPath: path,
            backupPath: CoreConfigBackupFilePath,
          },
          { exists: FileExists, move: MoveFile, remove: RemoveFile },
        )
      } catch (error) {
        await RemoveFile(path).catch(() => undefined)
        throw error
      }
      if (generation !== processGeneration) throw new Error('Core startup cancelled')
      nodeCatalog.value = catalog
      if (catalog) {
        await WriteFile(catalogPath, JSON.stringify(catalog)).catch((error) =>
          logsStore.recordKernelLog(String(error)),
        )
      }
      startedProcess = await runCoreProcess(isAlpha, generation, (process) => {
        startedProcess = process
      })
      await onCoreStarted(startedProcess)
    } catch (error) {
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
  const restartCore = (
    cleanupTask?: () => Promise<any>,
    keepRuntimeProfile = false,
    maintenance = false,
  ) => applyCore({ cleanupTask, keepRuntimeProfile, maintenance })

  const applyCore = async ({
    cleanupTask,
    keepRuntimeProfile = false,
    maintenance = false,
    automatic = false,
  }: {
    cleanupTask?: () => Promise<any>
    keepRuntimeProfile?: boolean
    maintenance?: boolean
    automatic?: boolean
  }) => {
    assertCoreIdle()
    restarting.value = true
    const session = sessionRevision
    const generation = processGeneration
    const profile = keepRuntimeProfile ? runtimeProfile : undefined
    let candidate: Candidate | undefined
    try {
      // Maintenance actions may replace the executable. They validate after cleanup.
      if (!maintenance && !cleanupTask && !hasLifecycleHooks()) {
        if (!running.value) throw new Error('The core is not running')
        const pid = corePid.value
        const snapshot = keepRuntimeProfile
          ? undefined
          : await CoreApplySnapshot().catch(async (error) => {
              if (session === sessionRevision) await reconcileCore()
              throw error
            })
        if (snapshot && pid > 0 && snapshot.pid !== pid)
          throw new Error('Core process changed. Refresh before applying.')
        candidate = await prepareCore(generation, profile)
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
        if (snapshot) {
          if (!candidate.catalog) throw new Error('Missing candidate catalog')
          // The server owns the transition. Keep the current process's exit
          // callback valid if the candidate leaves the process in place.
          applyingCandidate = true
          ++refreshRevision
          const operation = candidate.path.slice(CoreConfigStagedFilePath.length + 1)
          const result = await ApplyCoreCandidate(
            snapshot,
            operation,
            candidate.catalog.profileId,
            candidate.catalog,
            automatic,
          )
            .finally(() => {
              applyingCandidate = false
            })
            .catch(async (error) => {
              if (session === sessionRevision) await reconcileCore()
              throw error
            })
          if (session !== sessionRevision) return
          runtimeProfile = undefined
          if (result.state === 'unchanged') {
            await refreshConfig()
            if (session === sessionRevision && candidate.version === configurationVersion())
              needRestart.value = false
            return
          }
          ++processGeneration
          destroyWebsocket()
          await attachCore(result.pid)
          if (result.state === 'restored') {
            markPending()
            throw new Error('Core startup failed. The previous configuration was restored.')
          }
          if (candidate.version !== configurationVersion()) markPending()
          return
        }
      }
      await doStopCore()
      if (session !== sessionRevision) return
      await cleanupTask?.()
      if (session !== sessionRevision) return
      await doStartCore(profile, candidate)
    } catch (error) {
      if (session === sessionRevision && running.value && !maintenance && !cleanupTask)
        markPending()
      throw error
    } finally {
      if (candidate) await RemoveFile(candidate.path).catch(() => undefined)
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

  eventBus.on('profileChange', ({ id, metadataOnly }) => {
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
    needRestart.value = true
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

  eventBus.on('subscriptionChange', ({ id }) => {
    const profile = profilesStore.currentProfile
    if (
      running.value &&
      profile &&
      profileUsesSubscription(profile, id, nodeGroupsStore.nodeGroups)
    )
      needRestart.value = true
  })

  eventBus.on('subscriptionsChange', (change) => {
    const profile = profilesStore.currentProfile
    const ids = change?.ids || subscribesStore.subscribes.map((subscription) => subscription.id)
    if (
      running.value &&
      profile &&
      ids.some((id) => profileUsesSubscription(profile, id, nodeGroupsStore.nodeGroups))
    ) {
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
    if (application.state === 'unchanged') return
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
      if (running.value) markPending()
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
    runtimeProfile = undefined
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
    async syncManagedCore() {
      if (starting.value || stopping.value || restarting.value) return
      const revision = sessionRevision
      const generation = processGeneration
      const pid = await findOwnedCore()
      if (revision !== sessionRevision || generation !== processGeneration || corePid.value === pid)
        return
      if (pid <= 0) {
        if (running.value) await onCoreStopped()
        return
      }
      ++processGeneration
      ++refreshRevision
      destroyWebsocket()
      runtimeProfile = undefined
      await attachCore(pid, true)
    },
    detachCore,
    pid: corePid,
    syncSubscriptionApplication,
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
    config,
    proxies,
    getNodePreferenceKey,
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
