import { defineStore } from 'pinia'
import { computed, ref } from 'vue'
import { parse } from 'yaml'

import {
  CommitSubscriptionBatch,
  ConfirmWebSubscriptionWorkflow,
  type WorkflowPreview,
  CoreSelectionStamp,
  RefreshSubscriptionUsage,
  UpdateSubscriptionSettings,
} from '@/bridge/browser/go/bridge/App'

import { ReadFile, Requests, GetSystemProxy } from '@/bridge'
import {
  DefaultSubscribeScript,
  SubscribesFilePath,
  NodeGroupsFilePath,
  ProfilesFilePath,
} from '@/constant/app'
import { DefaultExcludeProtocols } from '@/constant/kernel'
import { PluginTriggerEvent, RequestMethod, RequestProxyMode } from '@/enums/app'
import {
  useAppSettingsStore,
  usePluginsStore,
  useProfilesStore,
  useNodeGroupsStore,
} from '@/stores'
import {
  sampleID,
  isValidSubJson,
  isValidSubYAML,
  isValidBase64,
  stringifyNoFolding,
  omitArray,
  asyncPool,
  eventBus,
  buildSmartRegExp,
  GetRequestProxy,
  getUserAgent,
  migrateSubscribes,
  decryptEncryptedSubscription,
  getHeaderValue,
  isEncryptedSubscription,
  isSubscriptionShareLinkList,
  normalizeSubscriptionProxies,
  reconcileSubscriptionProxyIds,
  SubscriptionEncryptionHeader,
  deepClone,
} from '@/utils'
import { withConfigMutation, parseResourceList } from '@/utils/configPersistence'
import { readAnnouncement } from '@/utils/subscriptionAlerts'
import {
  batchFields,
  skipReason,
  type BatchProgress,
  type BatchReport,
  type BatchRequest,
} from '@/utils/subscriptionBatch'
import {
  extractSubscriptionConfig,
  validateSubscriptionEntries,
  validateSubscriptionChanges,
  prefixSubscriptionReferences,
  processedSubscriptionPath,
} from '@/utils/subscriptionConfig'
import { changedSubscriptionIds, diffSubscription } from '@/utils/subscriptionDiff'

import type { ConfigFileWrite } from '@/utils/fileTransaction'

import {
  readOptionalText,
  revisionOf,
  useResourceVersions,
  type EditorSnapshot,
} from './resourceVersions'

// Some providers report only a subset, or omit the header on node updates.
const usageFromHeader = (header: unknown) => {
  const values: Partial<Pick<App.Subscription, 'upload' | 'download' | 'total' | 'expire'>> = {}
  for (const part of (Array.isArray(header) ? header.join(';') : String(header ?? '')).split(';')) {
    const match = /^\s*(upload|download|total|expire)\s*=\s*(\d+)\s*$/i.exec(part)
    if (!match) continue
    const key = match[1]!.toLowerCase() as keyof typeof values
    const value = Number(match[2]) * (key === 'expire' ? 1000 : 1)
    if (Number.isSafeInteger(value)) values[key] = value
  }
  return values
}

export const useSubscribesStore = defineStore('subscribes', () => {
  const subscribes = ref<App.Subscription[]>([])

  const defaultOutboundIds = ['outbound-select', 'outbound-urltest']

  const resources = useResourceVersions()
  let session = 0
  const stopSession = () => {
    ++session
    resources.endSession()
    for (const s of subscribes.value) s.updating = false
  }
  const setupSubscribes = async () => {
    stopSession()
    const active = session
    const data = await readOptionalText(SubscribesFilePath)
    if (active !== session) return
    replaceSnapshot(data, false)

    await migrateSubscribes(subscribes.value, saveSubscribes)
  }

  const serialize = (subscriptions: App.Subscription[]) =>
    stringifyNoFolding(omitArray(subscriptions, ['updating']))
  const saveSubscribes = () =>
    withConfigMutation(() => resources.write(SubscribesFilePath, serialize(subscribes.value)))

  // Patches may also include changes from another editor. Publish the exact
  // snapshot associated with the revision and keep in-flight downloads marked busy.
  const replaceSnapshot = (raw?: string, keepBusy = true) => {
    const records = parseResourceList<App.Subscription>(raw)
    const busy = new Set(subscribes.value.filter((s) => s.updating).map((s) => s.id))
    for (const record of records) record.updating = keepBusy && busy.has(record.id)
    resources.track(SubscribesFilePath, raw)
    subscribes.value = records
  }

  const reloadFromDisk = (options: { emitChanges?: boolean; isCurrent?: () => boolean } = {}) => {
    const active = session
    const valid = () => active === session && (options.isCurrent?.() ?? true)
    return withConfigMutation(async () => {
      if (!valid()) return []
      const data = await readOptionalText(SubscribesFilePath)
      if (!valid()) return []
      const previous = subscribes.value
      replaceSnapshot(data)
      const ids = changedSubscriptionIds(previous, subscribes.value)
      if (options.emitChanges) eventBus.emit('subscriptionsChange', { ids })
      return ids
    })
  }

  const resolveSubscribeRequestProxy = async (
    requestProxyMode: App.RequestProxyMode,
    customProxy: string,
    explicitRequestProxyMode?: App.RequestProxyMode,
  ) => {
    const appSettingsStore = useAppSettingsStore()
    const global = !requestProxyMode || requestProxyMode === RequestProxyMode.Global
    const mode = global ? appSettingsStore.app.requestProxyMode : requestProxyMode
    const proxy = await GetRequestProxy(mode, global ? undefined : customProxy)
    if (mode === RequestProxyMode.Custom && !proxy) throw new Error('proxyUnavailable')
    if (proxy || explicitRequestProxyMode) return proxy

    if (
      requestProxyMode !== RequestProxyMode.System ||
      appSettingsStore.app.requestProxyMode !== RequestProxyMode.Kernel
    ) {
      return proxy
    }

    if (await GetSystemProxy().catch(() => '')) return ''
    return GetRequestProxy(RequestProxyMode.Kernel)
  }

  const addSubscribeToDefaultOutbounds = (s: App.Subscription, profile?: App.Profile) => {
    if (!profile) return false
    let changed = false
    defaultOutboundIds.forEach((id) => {
      const outbound = profile.outbounds.find((item) => item.id === id)
      if (!outbound || !['selector', 'urltest'].includes(outbound.type)) return
      if (outbound.outbounds.some((item) => item.type === 'Subscription' && item.id === s.id))
        return
      outbound.outbounds.push({ id: s.id, tag: s.id, type: 'Subscription' })
      changed = true
    })
    return changed
  }

  const publishProfiles = (profiles: App.Profile[]) => {
    const store = useProfilesStore()
    profiles.forEach((profile, index) => Object.assign(store.profiles[index]!, profile))
  }

  const referenceChanges = computed(() => {
    const store = useProfilesStore()
    const ids = new Set(subscribes.value.map((s) => s.id))
    return store.profiles.flatMap((profile) =>
      profile.outbounds.flatMap((outbound) => {
        const refs = new Set(
          outbound.outbounds.filter((item) => item.type === 'Subscription').map((item) => item.id),
        )
        const remove = outbound.outbounds.filter(
          (item) => item.type === 'Subscription' && !ids.has(item.id),
        )
        const add =
          profile.id === store.currentProfile?.id &&
          defaultOutboundIds.includes(outbound.id) &&
          ['selector', 'urltest'].includes(outbound.type)
            ? [...ids].filter((id) => !refs.has(id))
            : []
        return add.length || remove.length
          ? [
              {
                profile: profile.id,
                outbound: outbound.id,
                remove: remove.map((item) => item.id),
                add,
              },
            ]
          : []
      }),
    )
  })
  const pendingReferences = computed(() =>
    referenceChanges.value.reduce((n, c) => n + c.add.length + c.remove.length, 0),
  )
  const syncSubscribeOutboundRefs = () =>
    withConfigMutation(async () => {
      const changes = referenceChanges.value
      const store = useProfilesStore()
      let added = 0
      let removed = 0
      if (changes.length) {
        const profiles = deepClone(store.profiles)
        const changed = new Set<string>()
        for (const change of changes) {
          const outbound = profiles
            .find((p) => p.id === change.profile)!
            .outbounds.find((o) => o.id === change.outbound)!
          const stale = new Set(change.remove)
          outbound.outbounds = outbound.outbounds.filter(
            (item) => item.type !== 'Subscription' || !stale.has(item.id),
          )
          for (const id of change.add)
            outbound.outbounds.push({ id, tag: id, type: 'Subscription' })
          added += change.add.length
          removed += change.remove.length
          changed.add(change.profile)
        }
        await store.writeProfiles(profiles)
        publishProfiles(profiles)
        changed.forEach((id) => eventBus.emit('profileChange', { id }))
      }
      return { added, removed }
    })

  const addSubscribe = (s: App.Subscription, attachToCurrentProfile = true, nodeContent?: string) =>
    withConfigMutation(async () => {
      const profilesStore = useProfilesStore()
      const profiles = deepClone(profilesStore.profiles)
      const current = profiles.find((profile) => profile.id === profilesStore.currentProfile?.id)
      const changed = attachToCurrentProfile && addSubscribeToDefaultOutbounds(s, current)
      const content = serialize([...subscribes.value, s])
      const files = [{ path: SubscribesFilePath, content }]
      const deps: Record<string, string> = {}
      if (nodeContent !== undefined) {
        validateSubscriptionChanges(
          [],
          extractSubscriptionConfig(JSON.parse(nodeContent)).outbounds,
          s.importedDns,
        )
        files.push({ path: s.path, content: nodeContent })
        deps[s.path] = 'missing'
      }
      if (changed) await profilesStore.writeProfiles(profiles, files, deps)
      else await resources.persist(files, deps)
      subscribes.value.push(s)
      if (changed) publishProfiles(profiles)
      // A new HTTP subscription has no runtime nodes until its first successful refresh.
      if (s.proxies.length) eventBus.emit('subscriptionChange', { id: s.id })
    })

  const importSubscribe = async (name: string, url: string) => {
    await addSubscribe(getSubscribeTemplate(name, { url }))
  }

  const deleteSubscribe = (id: string) =>
    withConfigMutation(async () => {
      const idx = subscribes.value.findIndex((v) => v.id === id)
      if (idx === -1) return
      const profilesStore = useProfilesStore()
      const profiles = deepClone(profilesStore.profiles)
      const changed = new Set<string>()
      profiles.forEach((profile) =>
        profile.outbounds.forEach((outbound) => {
          outbound.outbounds = outbound.outbounds.filter((item) => {
            if (item.type !== id && !(item.type === 'Subscription' && item.id === id)) return true
            changed.add(profile.id)
            return false
          })
        }),
      )
      const content = serialize(subscribes.value.filter((s) => s.id !== id))
      const groupsStore = useNodeGroupsStore()
      const groupChanges: string[] = []
      const groups = groupsStore.nodeGroups.map((group) => {
        const members = group.members.filter((member) => member.subscription_id !== id)
        const pinned_members = group.pinned_members?.filter(
          (member) => member.subscription_id !== id,
        )
        const excluded_members = group.excluded_members?.filter(
          (member) => member.subscription_id !== id,
        )
        const subscription_ids = group.subscription_ids.filter((value) => value !== id)
        if (
          pinned_members?.length === group.pinned_members?.length &&
          excluded_members?.length === group.excluded_members?.length &&
          members.length === group.members.length &&
          subscription_ids.length === group.subscription_ids.length
        )
          return group
        groupChanges.push(group.id)
        return { ...group, members, subscription_ids, pinned_members, excluded_members }
      })
      const groupVersion = { [NodeGroupsFilePath]: resources.versions[NodeGroupsFilePath]! }
      const files = [
        { path: SubscribesFilePath, content },
        ...(groupChanges.length
          ? [{ path: NodeGroupsFilePath, content: stringifyNoFolding(groups) }]
          : []),
      ]
      if (changed.size) await profilesStore.writeProfiles(profiles, files, groupVersion)
      else
        await resources.persist(files, {
          ...groupVersion,
          [ProfilesFilePath]: profilesStore.getRevision(),
        })
      if (groupChanges.length) groupsStore.nodeGroups = groups
      groupChanges.forEach((id) => eventBus.emit('nodeGroupChange', { id }))
      subscribes.value.splice(idx, 1)
      if (changed.size) publishProfiles(profiles)
      changed.forEach((id) => eventBus.emit('profileChange', { id }))
      eventBus.emit('subscriptionChange', { id })
    })

  const editSubscriptionSettings = (original: App.Subscription, draft: App.Subscription) =>
    withConfigMutation(async () => {
      const current = getSubscribeById(original.id)
      if (!current) throw new Error(`${original.id} Not Found`)
      const changes = Object.fromEntries(
        (Object.keys(draft) as (keyof App.Subscription)[])
          .filter((key) => JSON.stringify(original[key]) !== JSON.stringify(draft[key]))
          .map((key) => [key, { before: original[key], after: draft[key] }]),
      )
      if (!Object.keys(changes).length) return
      await UpdateSubscriptionSettings(original.id, changes)
      replaceSnapshot(await ReadFile(SubscribesFilePath))
      if (Object.keys(changes).some((key) => key !== 'updatePolicy'))
        eventBus.emit('subscriptionChange', { id: original.id })
    })

  const editSubscribe = (
    id: string,
    s: App.Subscription,
    nodeChanges?: {
      snapshot: EditorSnapshot
      content: string
      assignments: { groupId: string; nodeId: string }[]
    },
  ) =>
    withConfigMutation(async () => {
      const idx = subscribes.value.findIndex((v) => v.id === id)
      if (idx === -1) throw new Error(`${id} Not Found`)
      const previous = subscribes.value[idx]!
      if (nodeChanges) {
        if (
          previous.path !== s.path ||
          resources.versions[SubscribesFilePath] !== nodeChanges.snapshot.metadata
        )
          throw new Error('Subscription changed while editing. Reopen the editor.')
        const before = previous.proxies.length
          ? extractSubscriptionConfig(JSON.parse(nodeChanges.snapshot.raw!)).outbounds
          : []
        const after = extractSubscriptionConfig(JSON.parse(nodeChanges.content)).outbounds
        validateSubscriptionChanges(before, after, s.importedDns)
        s = {
          ...s,
          lastDiff: diffSubscription(
            previous.proxies,
            before,
            s.proxies,
            after,
            previous.importedDns,
            s.importedDns,
            previous.lastDiff,
            sampleID(),
          ),
        }
      }
      const next = subscribes.value.map((value, index) => (index === idx ? s : value))
      const content = serialize(next)
      if (nodeChanges) {
        const files = [
          { path: s.path, content: nodeChanges.content },
          { path: SubscribesFilePath, content },
        ]
        const store = useNodeGroupsStore()
        const groups = deepClone(store.nodeGroups)
        const changed = new Set<string>()
        for (const { groupId, nodeId } of nodeChanges.assignments) {
          const group = groups.find((item) => item.id === groupId)
          if (group?.mode !== 'manual') throw new Error(`Manual node group not found: ${groupId}`)
          const proxy = s.proxies.find((item) => item.id === nodeId)
          if (
            !proxy ||
            group.members.some((item) => item.subscription_id === id && item.node_id === nodeId)
          )
            continue
          group.members.push({ subscription_id: id, node_id: nodeId, last_known_tag: proxy.tag })
          changed.add(groupId)
        }
        if (changed.size)
          files.push({ path: NodeGroupsFilePath, content: stringifyNoFolding(groups) })
        await resources.persist(files, { [s.path]: revisionOf(nodeChanges.snapshot.raw) })
        if (changed.size) store.nodeGroups = groups
        for (const groupId of changed) eventBus.emit('nodeGroupChange', { id: groupId })
      } else {
        await resources.write(SubscribesFilePath, content)
      }
      subscribes.value.splice(idx, 1, s)
      if (!nodeChanges || changedSubscriptionIds([previous], [s]).length)
        eventBus.emit('subscriptionChange', { id })
    })

  const _doUpdateSub = async (
    s: App.Subscription,
    options: Partial<App.Subscription> = {},
    batch?: { onParsing: () => void },
  ) => {
    s = deepClone(s)
    const expected = serialize([s])
    const originalPath = s.path
    const sourcePath = s.type === 'File' ? s.url : undefined
    const previousMetadata = deepClone(s.proxies)
    const previousDns = deepClone(s.importedDns ?? null)
    const previousDiff = s.lastDiff && deepClone(s.lastDiff)
    const previousBody = await readOptionalText(s.path)
    let sourceBody: string | undefined
    const processedBefore =
      s.type === 'File' && s.path === s.url
        ? await readOptionalText(processedSubscriptionPath(s.id, s.url))
        : undefined
    let previousOutbounds: Recordable[] = []
    if (previousBody) {
      try {
        const parsed = JSON.parse(previousBody)
        previousOutbounds = extractSubscriptionConfig(parsed).outbounds
      } catch {
        // A missing or legacy cache only disables content-based identity matching.
      }
    }
    let body = ''
    let proxies: Record<string, any>[] = []
    let importedDns: App.Subscription['importedDns']
    let preserveCachedDns = false

    if (s.type === 'Manual') {
      body = await ReadFile(s.path)
    }

    if (s.type === 'File') {
      body = s.url === s.path && previousBody !== undefined ? previousBody : await ReadFile(s.url)
      sourceBody = body
    }

    if (s.type === 'Http') {
      const requestProxyMode = options.requestProxyMode ?? s.requestProxyMode
      const responseHeaders = s.header?.response ?? {}
      const { headers: h, body: b } = await Requests({
        method: options.requestMethod ?? (s.requestMethod || RequestMethod.Get),
        url: options.url ?? s.url,
        headers: { ...s.header?.request, ...options.header?.request },
        autoTransformBody: false,
        options: {
          Insecure: options.inSecure ?? s.inSecure,
          MaxResponseBytes: 16 << 20,
          Proxy: await resolveSubscribeRequestProxy(
            requestProxyMode,
            options.customProxy ?? s.customProxy,
            options.requestProxyMode,
          ),
          Timeout: options.requestTimeout ?? s.requestTimeout,
        },
      })
      Object.assign(h, responseHeaders, options.header?.response)
      const usage = usageFromHeader(
        getHeaderValue(options.header?.response ?? {}, 'Subscription-Userinfo') ??
          getHeaderValue(responseHeaders, 'Subscription-Userinfo') ??
          getHeaderValue(h, 'Subscription-Userinfo'),
      )
      const announcement = readAnnouncement(options.header?.response ?? {}, responseHeaders, h)
      if (announcement !== undefined) {
        s.announcement = announcement
        s.announcementAt = Date.now()
      }
      const fields = Object.keys(usage)
      if (fields.length) {
        Object.assign(s, usage)
        s.usageFields = [...new Set([...(s.usageFields ?? []), ...fields])]
        s.usageSnapshotFields = fields
        s.usageUpdatedAt = Date.now()
      }
      body = b
      const encryptionHeader = getHeaderValue(h, SubscriptionEncryptionHeader)
      if (isEncryptedSubscription(encryptionHeader)) {
        const decryptPassword = options.decryptPassword ?? s.decryptPassword
        if (!decryptPassword) {
          throw 'Subscription is encrypted. Set a decrypt password first'
        }

        const decryptedBody = await decryptEncryptedSubscription(decryptPassword, body)
        if (!decryptedBody) {
          throw 'Failed to decrypt subscription. Check the decrypt password'
        }
        body = decryptedBody
      }
    }

    batch?.onParsing()
    const jsonSubscription = isValidSubJson(body)
    if (jsonSubscription || isValidSubYAML(body)) {
      const parsed = jsonSubscription ? JSON.parse(body) : parse(body)
      const extracted = extractSubscriptionConfig(parsed)
      proxies = extracted.outbounds
      importedDns = extracted.importedDns
      preserveCachedDns =
        Array.isArray(parsed) &&
        (s.type === 'Manual' ||
          (s.type === 'File' &&
            (s.url === s.path || s.path === processedSubscriptionPath(s.id, s.url))))
    } else if (isValidBase64(body)) {
      proxies = [{ base64: body }]
    } else if (isSubscriptionShareLinkList(body)) {
      // Treat line-based share links the same as base64 subscriptions.
      proxies = [{ base64: body }]
    } else {
      throw 'Not a valid subscription data'
    }

    const pluginStore = usePluginsStore()

    const encoded = typeof proxies[0]?.base64 === 'string'
    proxies = await pluginStore.onSubscribeTrigger(proxies, s)
    proxies = await normalizeSubscriptionProxies(proxies, {
      resolverTags: (importedDns || (preserveCachedDns ? s.importedDns : undefined))?.servers
        .map((server) => server.tag)
        .filter((tag): tag is string => typeof tag === 'string'),
    })

    // Arbitrary text can decode as URL-safe base64 without containing a single link.
    // Do not replace a valid cache when the converter recognized nothing.
    if (encoded && !proxies.length) throw new Error('No valid subscription links')
    if (proxies.some((proxy) => proxy.name && !proxy.tag) || proxies[0]?.base64) {
      throw 'You need to install the [节点转换] plugin first'
    }

    proxies = validateSubscriptionEntries(proxies)

    if (s.type !== 'Manual') {
      const r1 = s.include?.trim() && buildSmartRegExp(s.include)
      const r2 = s.exclude?.trim() && buildSmartRegExp(s.exclude)
      const r3 = s.includeProtocol?.trim() && buildSmartRegExp(s.includeProtocol)
      const r4 = s.excludeProtocol?.trim() && buildSmartRegExp(s.excludeProtocol)

      proxies = proxies.filter((v) => {
        const flag1 = r1 ? r1.test(v.tag) : true
        const flag2 = r2 ? r2.test(v.tag) : false
        const flag3 = r3 ? r3.test(v.type) : true
        const flag4 = r4 ? r4.test(v.type) : false
        return flag1 && !flag2 && flag3 && !flag4
      })

      prefixSubscriptionReferences(proxies, importedDns, s.proxyPrefix)
    }

    if (!preserveCachedDns) s.importedDns = importedDns
    s.updateTime = Date.now()
    s.proxies = reconcileSubscriptionProxyIds(
      previousMetadata,
      previousOutbounds,
      proxies,
      sampleID,
    )
    const preScriptMetadata = deepClone(s.proxies)
    const preScriptOutbounds = deepClone(proxies)

    const fn = new window.AsyncFunction(
      'proxies',
      'subscription',
      `${s.script?.trim() || DefaultSubscribeScript}; return await ${PluginTriggerEvent.OnSubscribe}(proxies, subscription)`,
    ) as (
      proxies: Recordable[],
      subscription: App.Subscription,
    ) => Promise<{ proxies: Recordable[]; subscription: App.Subscription }>

    const { proxies: _proxies, subscription } = await fn(proxies, s)

    validateSubscriptionEntries(_proxies)
    Object.assign(s, subscription)
    validateSubscriptionChanges(previousOutbounds, _proxies, s.importedDns)
    s.proxies = reconcileSubscriptionProxyIds(
      preScriptMetadata,
      preScriptOutbounds,
      _proxies,
      sampleID,
    )

    const nodes = omitArray(_proxies, ['__id__', '__tmp__id__'])
    s.lastDiff = diffSubscription(
      previousMetadata,
      previousOutbounds,
      s.proxies,
      nodes,
      previousDns,
      s.importedDns,
      previousDiff,
      sampleID(),
    )
    if (s.type === 'File' && s.url === s.path) {
      // Keep the editable source in place. Materialize transformed nodes separately.
      let original: unknown
      try {
        original = JSON.parse(body)
      } catch {
        /* Non-JSON sources need a cache. */
      }
      if (JSON.stringify(original) !== JSON.stringify(nodes))
        s.path = processedSubscriptionPath(s.id, s.url)
    }
    const cache: ConfigFileWrite[] =
      s.type === 'File' && s.url === s.path
        ? []
        : [{ path: s.path, content: JSON.stringify(nodes, null, 2) }]
    const dependencies: Record<string, string> = { [originalPath]: revisionOf(previousBody) }
    if (sourcePath) dependencies[sourcePath] = revisionOf(sourceBody)
    if (s.path !== originalPath) dependencies[s.path] = revisionOf(processedBefore)
    return {
      subscription: s,
      cache,
      dependencies,
      expected,
      originalPath,
      previousBody,
      sourceBody,
      processedBefore,
    }
  }

  const assertUnchanged = async (
    id: string,
    prepared: Awaited<ReturnType<typeof _doUpdateSub>>,
  ) => {
    const current = subscribes.value.find((subscription) => subscription.id === id)
    if (
      !current ||
      serialize([current]) !== prepared.expected ||
      (await readOptionalText(prepared.originalPath)) !== prepared.previousBody
    )
      throw new Error('Subscription changed while updating; retry the refresh')
    return current
  }

  const refreshUsage = (id: string) =>
    withConfigMutation(async () => {
      const subscription = subscribes.value.find((s) => s.id === id)
      if (!subscription || subscription.type !== 'Http' || subscription.disabled) {
        throw new Error('subscribes.usageUnavailable')
      }
      const proxy = await resolveSubscribeRequestProxy(
        subscription.requestProxyMode,
        subscription.customProxy,
      )
      const { reported } = await RefreshSubscriptionUsage(id, proxy, getUserAgent())
      if (reported) replaceSnapshot(await ReadFile(SubscribesFilePath))
      return reported
    })

  const selectionBeforeDownload = async () => {
    if (!useAppSettingsStore().app.autoRestartKernel) return undefined
    try {
      return await CoreSelectionStamp()
    } catch {
      return ''
    }
  }

  const updateSubscribe = async (id: string, options: Partial<App.Subscription> = {}) => {
    const active = session
    const s = subscribes.value.find((v) => v.id === id)
    if (!s) throw id + ' Not Found'
    if (s.disabled) throw s.name + ' Disabled'
    try {
      s.updating = true
      const startSelection = await selectionBeforeDownload()
      const prepared = await _doUpdateSub(s, options)
      await withConfigMutation(async () => {
        const current = await assertUnchanged(id, prepared)
        if (active !== session) throw new Error('Session changed')
        const next = subscribes.value.map((value) =>
          value.id === id ? prepared.subscription : value,
        )
        await resources.persist(
          [...prepared.cache, { path: SubscribesFilePath, content: serialize(next) }],
          prepared.dependencies,
        )
        if (active !== session) return
        const changed = changedSubscriptionIds([current], [prepared.subscription]).length > 0
        Object.assign(current, prepared.subscription)
        if (changed) eventBus.emit('subscriptionChange', { id, startSelection })
      })
    } catch (error: any) {
      throw `Failed to update subscription [${s.name}]. Reason: ${error.message || error}`
    } finally {
      s.updating = false
      const current = subscribes.value.find((subscription) => subscription.id === id)
      if (current && active === session) current.updating = false
    }
    return `Subscription [${s.name}] updated successfully.`
  }

  const updateSubscribes = async (options: { throwOnFailure?: boolean } = {}) => {
    const startSelection = await selectionBeforeDownload()
    const active = session
    const prepared = new Map<string, Awaited<ReturnType<typeof _doUpdateSub>>>()
    const update = async (s: App.Subscription) => {
      const result = { ok: true, id: s.id, name: s.name, result: '' }
      try {
        if (active !== session) throw new Error('Session changed')
        s.updating = true
        prepared.set(s.id, await _doUpdateSub(s))
        result.result = `Subscription [${s.name}] updated successfully.`
      } catch (error: any) {
        result.ok = false
        result.result = `Failed to update subscription [${s.name}]. Reason: ${error.message || error}`
      } finally {
        s.updating = false
        const current = getSubscribeById(s.id)
        if (current && active === session) current.updating = false
      }
      return result
    }
    const result = await asyncPool(
      5,
      subscribes.value.filter((v) => !v.disabled),
      update,
    )
    if (prepared.size)
      await withConfigMutation(async () => {
        const dependencies: Record<string, string> = Object.create(null)
        for (const [id, value] of prepared) {
          await assertUnchanged(id, value)
          for (const [path, revision] of Object.entries(value.dependencies)) {
            if (dependencies[path] && dependencies[path] !== revision)
              throw new Error('Subscription changed while updating')
            dependencies[path] = revision
          }
        }
        if (active !== session) throw new Error('Session changed')
        const next = subscribes.value.map((s) => prepared.get(s.id)?.subscription || s)
        await resources.persist(
          [
            ...[...prepared.values()].flatMap((value) => value.cache),
            { path: SubscribesFilePath, content: serialize(next) },
          ],
          dependencies,
        )
        if (active !== session) return
        const changed = changedSubscriptionIds(subscribes.value, next)
        subscribes.value.forEach((s) => {
          const updated = prepared.get(s.id)
          if (updated) Object.assign(s, updated.subscription, { updating: false })
        })
        eventBus.emit('subscriptionsChange', {
          ids: changed,
          startSelection,
          deferApply: result.some((v) => !v.ok || !v.value?.ok),
        })
      })
    const output = result.flatMap((v) => (v.ok && v.value) || [])
    if (options.throwOnFailure) {
      const failed = output.filter((item) => !item.ok)
      if (failed.length) throw new Error(failed.map((item) => item.result).join('\n'))
    }
    return output
  }

  const updateSelected = async (
    ids: string[],
    requestProxyMode?: App.RequestProxyMode,
    progress?: BatchProgress,
    sessionValid = () => true,
    workflow?: WorkflowPreview,
  ): Promise<BatchReport> => {
    const started = session
    const isCurrent = () => started === session && sessionValid()
    const revision = resources.versions[SubscribesFilePath]!
    if (workflow) {
      if (
        workflow.executor !== 'web' ||
        !workflow.token ||
        workflow.subscriptionRevision !== revision ||
        !ids.length ||
        ids.length !== workflow.items.length ||
        ids.some((id, i) => id !== workflow.items[i]?.id || !!skipReason(getSubscribeById(id)))
      )
        throw new Error('workflowConflict')
      if (!(await ConfirmWebSubscriptionWorkflow(workflow.token)) || !isCurrent())
        throw new Error('workflowExpired')
    }
    const report: BatchReport = { batchId: sampleID(), items: [], changedIds: [] }
    const work = new Map<string, App.Subscription>()
    for (const id of new Set(ids)) {
      const sub = getSubscribeById(id)
      const reason = skipReason(sub)
      report.items.push({ id, state: reason ? 'skipped' : 'failed', reason, retryable: false })
      if (sub && !reason) work.set(id, sub)
    }
    const prepared = new Map<string, Awaited<ReturnType<typeof _doUpdateSub>>>()
    const requests = new Map<string, BatchRequest['items'][number]>()
    let completed = 0
    progress?.('preparing', 0, work.size)
    for (const sub of work.values()) sub.updating = true
    try {
      const startSelection = workflow
        ? await CoreSelectionStamp().catch(() => '')
        : await selectionBeforeDownload()
      const active = report.items.filter((item) => work.has(item.id))
      const plan = new Map(workflow?.items.map((row) => [row.id, row]))
      await asyncPool(5, active, async (item) => {
        let parsing = false
        try {
          if (!isCurrent()) {
            item.reason = 'session'
            return
          }
          const original = deepClone(work.get(item.id)!)
          progress?.('fetching', completed, work.size)
          const planned = plan.get(item.id)
          const override = planned?.requestMode
          // Older previews only supplied the resolved mode. Never reactivate
          // a previous source URL when the subscription follows global settings.
          const globalCustom =
            planned?.customProxySource === 'global' ||
            (!planned?.customProxySource &&
              (!original.requestProxyMode || original.requestProxyMode === RequestProxyMode.Global))
          if (planned?.customProxySource === 'subscription' && !original.customProxy?.trim())
            throw new Error('proxyUnavailable')
          const result = await _doUpdateSub(
            original,
            {
              requestProxyMode: override && override !== 'file' ? override : requestProxyMode,
              customProxy: override === 'custom' && globalCustom ? '' : undefined,
            },
            {
              onParsing: () => {
                parsing = true
                progress?.('parsing', completed, work.size)
              },
            },
          )
          const fields = batchFields(original, result.subscription)
          if (!fields) {
            item.reason = 'unsupported'
            return
          }
          const previous = revisionOf(result.previousBody)
          requests.set(item.id, {
            id: item.id,
            fields,
            previous,
            source: original.type === 'File' ? revisionOf(result.sourceBody) : undefined,
            target:
              result.originalPath === result.subscription.path
                ? previous
                : revisionOf(result.processedBefore),
            cache: result.cache[0]?.content,
          })
          prepared.set(item.id, result)
        } catch {
          item.reason = parsing ? 'parse' : 'request'
          item.retryable = true
        } finally {
          completed++
        }
      })
      if (!prepared.size || !isCurrent()) return report
      const ready = active.filter((item) => prepared.has(item.id))
      const failCommit = (code: string) => {
        for (const item of ready) {
          item.reason = code
          item.state = code === 'conflict' ? 'conflict' : 'failed'
          item.retryable = code === 'save'
        }
      }
      progress?.('saving', completed, work.size)
      await withConfigMutation(async () => {
        if (!isCurrent()) return failCommit('session')
        if (resources.versions[SubscribesFilePath] !== revision) return failCommit('conflict')
        try {
          for (const [id, result] of prepared) await assertUnchanged(id, result)
        } catch {
          return failCommit('conflict')
        }
        if (!isCurrent()) return failCommit('session')
        const response = await CommitSubscriptionBatch({
          batchId: report.batchId,
          ...(workflow ? { workflowToken: workflow.token } : {}),
          revision,
          items: ready.map((item) => requests.get(item.id)!),
        }).catch(() => undefined)
        if (!isCurrent() || !response) return failCommit('unknown')
        if (!response.ok) return failCommit(response.code)
        if (!response.revision || ready.some((item) => !response.diffs?.[item.id]?.version))
          return failCommit('unknown')
        for (const item of ready) {
          const next = prepared.get(item.id)!.subscription
          next.lastDiff = response.diffs[item.id]!
          item.diff = next.lastDiff
          const current = getSubscribeById(item.id)!
          const changed = changedSubscriptionIds([current], [next]).length > 0
          item.state = changed ? 'updated' : 'unchanged'
          if (changed) report.changedIds.push(item.id)
          Object.assign(current, next)
        }
        resources.versions[SubscribesFilePath] = response.revision
        if (report.changedIds.length)
          eventBus.emit('subscriptionsChange', {
            ids: report.changedIds,
            ...(startSelection !== undefined && ready.length === report.items.length
              ? { startSelection }
              : {}),
            deferApply: !!workflow || ready.length !== report.items.length,
          })
      })
      return report
    } finally {
      for (const [id, sub] of work) {
        sub.updating = false
        const current = getSubscribeById(id)
        if (current && isCurrent()) current.updating = false
      }
      progress?.('done', completed, work.size)
    }
  }

  const getSubscribeById = (id: string) => subscribes.value.find((v) => v.id === id)

  const getSubscribeTemplate = (name = '', options: { url?: string } = {}): App.Subscription => {
    const id = sampleID()
    return {
      id: id,
      name: name,
      upload: 0,
      download: 0,
      total: 0,
      expire: 0,
      updateTime: 0,
      type: 'Http',
      url: options.url || '',
      website: '',
      decryptPassword: '',
      preferOutboundDns: false,
      outboundDns: [],
      path: `data/subscribes/${id}.json`,
      include: '',
      exclude: '',
      includeProtocol: '',
      excludeProtocol: DefaultExcludeProtocols,
      proxyPrefix: '',
      requestProxyMode: RequestProxyMode.Global,
      customProxy: '',
      disabled: false,
      inSecure: false,
      requestMethod: RequestMethod.Get,
      requestTimeout: 15,
      header: {
        request: {
          'User-Agent': 'clash.meta/mihomo',
        },
        response: {},
      },
      proxies: [],
      script: DefaultSubscribeScript,
    }
  }

  return {
    subscribes,
    setupSubscribes,
    stopSession,
    reloadFromDisk,
    saveSubscribes,
    addSubscribe,
    editSubscriptionSettings,
    editSubscribe,
    deleteSubscribe,
    pendingReferences,
    syncSubscribeOutboundRefs,
    updateSubscribe,
    refreshUsage,
    updateSubscribes,
    updateSelected,
    getSubscribeById,
    importSubscribe,
    getSubscribeTemplate,
  }
})
