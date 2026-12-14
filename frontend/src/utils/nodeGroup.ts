import { outboundReferences } from './profileReferences'

export interface ResolvedNodeGroupNode {
  subscription: App.Subscription
  proxy: App.Subscription['proxies'][number]
  key: string
  pinned?: boolean
  match?: {
    field: App.NodeGroupMatchField
    value: string
  }
}

export type NodeGroupIssue =
  | {
      type: 'missing-subscription'
      subscription_id: string
      node_id?: string
      label: string
    }
  | {
      type: 'missing-node'
      subscription_id: string
      node_id: string
      label: string
    }
  | {
      type: 'invalid-filter'
      field: 'include' | 'exclude'
      expression: string
    }

export interface NodeGroupResolution {
  nodes: ResolvedNodeGroupNode[]
  issues: NodeGroupIssue[]
  exceptions?: {
    key: string
    member: App.NodeGroupMember
    label: string
    status: 'inactive' | 'missing' | 'overflow' | 'pinned' | 'override' | 'excluded' | 'conflict'
  }[]
}

export interface NodeGroupDependency {
  profileId: string
  profileName: string
  outboundId: string
  outboundName: string
  viaGroupName?: string
}

export interface NodeGroupGraphIssue {
  type: 'missing-pre-proxy' | 'pre-proxy-cycle'
  groupId: string
  targetId?: string
  chain: string[]
}

export interface NodeGroupPreProxyHop {
  id: string
  name: string
  behavior?: App.NodeGroupOutletBehavior
}

export interface NodeGroupPreProxyChain {
  /** Transport order from entry upstream to target node group. */
  hops: NodeGroupPreProxyHop[]
  error?: 'missing' | 'cycle'
  missingId?: string
}

export const collectNodeGroupReachableIds = (
  rootIds: Iterable<string>,
  nodeGroups: Pick<App.NodeGroup, 'id' | 'pre_proxy_group_id'>[],
): Set<string> => {
  const byId = new Map(nodeGroups.map((group) => [group.id, group]))
  const visited = new Set<string>()
  const queue = [...rootIds]
  while (queue.length) {
    const current = queue.shift()!
    if (!current || visited.has(current)) continue
    visited.add(current)
    const next = byId.get(current)?.pre_proxy_group_id
    if (next && !visited.has(next)) queue.push(next)
  }
  return visited
}

export const findNodeGroupGraphIssues = (
  nodeGroups: Pick<App.NodeGroup, 'id' | 'pre_proxy_group_id'>[],
): NodeGroupGraphIssue[] => {
  const issues: NodeGroupGraphIssue[] = []
  const byId = new Map(nodeGroups.map((group) => [group.id, group]))

  nodeGroups.forEach((group) => {
    if (group.pre_proxy_group_id && !byId.has(group.pre_proxy_group_id)) {
      issues.push({
        type: 'missing-pre-proxy',
        groupId: group.id,
        targetId: group.pre_proxy_group_id,
        chain: [group.id, group.pre_proxy_group_id],
      })
    }
  })

  const visited = new Set<string>()
  const active = new Set<string>()
  const stack: string[] = []
  const seenCycles = new Set<string>()

  const visit = (id: string) => {
    if (active.has(id)) {
      const start = stack.indexOf(id)
      const chain = [...stack.slice(start), id]
      const key = [...new Set(chain)].sort().join('|')
      if (!seenCycles.has(key)) {
        seenCycles.add(key)
        issues.push({ type: 'pre-proxy-cycle', groupId: id, chain })
      }
      return
    }
    if (visited.has(id)) return

    visited.add(id)
    active.add(id)
    stack.push(id)
    const next = byId.get(id)?.pre_proxy_group_id
    if (next && byId.has(next)) visit(next)
    stack.pop()
    active.delete(id)
  }

  nodeGroups.forEach((group) => visit(group.id))
  return issues
}

export const wouldCreateNodeGroupCycle = (
  groupId: string,
  candidatePreProxyId: string,
  nodeGroups: Pick<App.NodeGroup, 'id' | 'pre_proxy_group_id'>[],
): boolean => {
  if (!candidatePreProxyId) return false
  if (candidatePreProxyId === groupId) return true
  const byId = new Map(nodeGroups.map((group) => [group.id, group]))
  const visited = new Set<string>([groupId])
  let current: string | undefined = candidatePreProxyId
  while (current) {
    if (visited.has(current)) return true
    visited.add(current)
    current = byId.get(current)?.pre_proxy_group_id
  }
  return false
}

export const resolveNodeGroupPreProxyChain = (
  groupId: string,
  nodeGroups: Pick<App.NodeGroup, 'id' | 'name' | 'pre_proxy_group_id' | 'pre_proxy_behavior'>[],
): NodeGroupPreProxyChain => {
  const byId = new Map(nodeGroups.map((group) => [group.id, group]))
  const hops: NodeGroupPreProxyHop[] = []
  const visited = new Set<string>()
  let currentId: string | undefined = groupId
  let behaviorForCurrent: App.NodeGroupOutletBehavior | undefined

  while (currentId) {
    if (visited.has(currentId)) {
      return { hops, error: 'cycle' }
    }
    visited.add(currentId)
    const current = byId.get(currentId)
    if (!current) {
      return { hops, error: 'missing', missingId: currentId }
    }
    hops.unshift({
      id: current.id,
      name: current.name || current.id,
      ...(behaviorForCurrent ? { behavior: behaviorForCurrent } : {}),
    })
    behaviorForCurrent = current.pre_proxy_behavior === 'auto' ? 'auto' : 'manual'
    currentId = current.pre_proxy_group_id || undefined
  }
  return { hops }
}

export const getNodeGroupPreProxyDependents = (
  groupId: string,
  nodeGroups: App.NodeGroup[],
): App.NodeGroup[] => nodeGroups.filter((group) => group.pre_proxy_group_id === groupId)

export const nodeGroupNodeKey = (subscriptionId: string, nodeId: string) =>
  `${subscriptionId}\u0000${nodeId}`

export const getNodeGroupRuntimeNames = (
  resolution: NodeGroupResolution,
  runtimeNames: string[],
  subscriptions: App.Subscription[] = [],
) => {
  const names = new Set<string>()
  const escapePattern = (value: string) => value.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')
  const isChainSuffix = (suffix: string) => /^ \[via [\s\S]+\](?: [1-9]\d*)?$/.test(suffix)
  const sources = new Set(subscriptions)
  const knownTags = new Set<string>()
  for (const { subscription, proxy } of resolution.nodes) {
    sources.add(subscription)
    knownTags.add(proxy.tag)
  }
  for (const source of sources) {
    for (const proxy of source.proxies || []) knownTags.add(proxy.tag)
  }

  // Index candidates once. Literal tags always take precedence over generated suffixes.
  const candidates = new Map<string, string[]>()
  const add = (tag: string, name: string) => {
    const list = candidates.get(tag)
    if (list) list.push(name)
    else candidates.set(tag, [name])
  }
  for (const name of runtimeNames) {
    if (knownTags.has(name)) {
      add(name, name)
      continue
    }
    // The longest literal prefix followed by a complete chain suffix wins.
    let boundary = name.lastIndexOf(' [via ')
    while (boundary >= 0) {
      const base = name.slice(0, boundary)
      if (base && knownTags.has(base) && isChainSuffix(name.slice(boundary))) {
        add(base, name)
        break
      }
      boundary = boundary > 0 ? name.lastIndexOf(' [via ', boundary - 1) : -1
    }
    if (boundary >= 0) continue
    // A qualified name can contain brackets in the tag or subscription name.
    // Leave the exact provider and numeric suffix checks to the matcher below.
    for (let i = name.indexOf(' ['); i >= 0; i = name.indexOf(' [', i + 2)) {
      const base = name.slice(0, i)
      if (knownTags.has(base)) add(base, name)
    }
  }
  resolution.nodes.forEach(({ subscription, proxy }) => {
    const possible = candidates.get(proxy.tag)
    if (!possible) return
    if (possible.length === 1 && possible[0] === proxy.tag) {
      names.add(proxy.tag)
      return
    }
    // Recognize both legacy "[Provider 2]" and "[Provider] 2" aliases, without
    // conflating "Provider" with "Provider Extra". Match literal tags first:
    // a user may legitimately name a node "Node [via Office]".
    const qualified = new RegExp(
      `^${escapePattern(proxy.tag)} \\[${escapePattern(subscription.name)}(?: [1-9]\\d*)?\\](?: [1-9]\\d*)?`,
    )
    const qualifiedNames: string[] = []
    const unqualifiedNames: string[] = []
    possible.forEach((name) => {
      if (name === proxy.tag) {
        unqualifiedNames.push(name)
        return
      }
      const alias = name.match(qualified)?.[0]
      if (alias && (name === alias || isChainSuffix(name.slice(alias.length)))) {
        qualifiedNames.push(name)
      } else if (name.startsWith(proxy.tag) && isChainSuffix(name.slice(proxy.tag.length))) {
        unqualifiedNames.push(name)
      }
    })
    // Legacy runtime names cannot identify the source of an unqualified duplicate.
    // Keep the established preference for subscription-qualified names.
    for (const name of qualifiedNames.length ? qualifiedNames : unqualifiedNames) names.add(name)
  })
  return names
}

const compileFilter = (
  expression: string,
  field: 'include' | 'exclude',
  issues: NodeGroupIssue[],
) => {
  if (!expression) return null
  try {
    return new RegExp(expression, 'i')
  } catch {
    issues.push({ type: 'invalid-filter', field, expression })
    return undefined
  }
}

const getMatchValue = (
  field: App.NodeGroupMatchField,
  subscription: App.Subscription,
  proxy: App.Subscription['proxies'][number],
) => {
  switch (field) {
    case 'name':
      return proxy.tag
    case 'protocol':
      return proxy.type
    case 'subscription':
      return subscription.name
    default:
      // Keep the original concatenation, including separators, for existing filters.
      return `${subscription.name} ${proxy.tag} ${proxy.type}`
  }
}

export const resolveNodeGroup = (
  group: App.NodeGroup,
  subscriptions: App.Subscription[],
): NodeGroupResolution => {
  const issues: NodeGroupIssue[] = []
  const nodes: ResolvedNodeGroupNode[] = []
  const seen = new Set<string>()
  const subscriptionsById = new Map(
    subscriptions.map((subscription) => [subscription.id, subscription]),
  )

  // Scan each source at most once per resolution. Index just the prefix needed
  // for sparse selections and preserve the first occurrence of duplicate IDs.
  type ProxyEntry = App.Subscription['proxies'][number]
  const indexes = new Map<string, { next: number; nodes: Map<string, ProxyEntry> }>()
  const findProxy = (subscription: App.Subscription, id: string) => {
    let index = indexes.get(subscription.id)
    if (!index) {
      index = { next: 0, nodes: new Map() }
      indexes.set(subscription.id, index)
    }
    const cached = index.nodes.get(id)
    if (cached) return cached
    const proxies = subscription.proxies
    while (index.next < proxies.length) {
      const node = proxies[index.next++]!
      if (!index.nodes.has(node.id)) index.nodes.set(node.id, node)
      if (node.id === id) return node
    }
  }

  const addNode = (
    subscription: App.Subscription,
    proxy: App.Subscription['proxies'][number],
    match?: ResolvedNodeGroupNode['match'],
  ) => {
    const key = nodeGroupNodeKey(subscription.id, proxy.id)
    if (seen.has(key)) return
    seen.add(key)
    nodes.push({ subscription, proxy, key, ...(match ? { match } : {}) })
  }

  if (group.mode === 'manual') {
    group.members.forEach((member) => {
      const subscription = subscriptionsById.get(member.subscription_id)
      if (!subscription) {
        issues.push({
          type: 'missing-subscription',
          subscription_id: member.subscription_id,
          node_id: member.node_id,
          label: member.last_known_tag || member.node_id,
        })
        return
      }
      const proxy = findProxy(subscription, member.node_id)
      if (!proxy) {
        issues.push({
          type: 'missing-node',
          subscription_id: member.subscription_id,
          node_id: member.node_id,
          label: member.last_known_tag || member.node_id,
        })
        return
      }
      addNode(subscription, proxy)
    })
    return { nodes, issues }
  }

  const include = compileFilter(group.include, 'include', issues)
  const exclude = compileFilter(group.exclude, 'exclude', issues)
  if (typeof include === 'undefined' || typeof exclude === 'undefined') {
    return { nodes: [], issues }
  }

  const sourceIds =
    group.source_scope === 'selected'
      ? new Set(group.subscription_ids)
      : new Set(subscriptions.map((subscription) => subscription.id))

  if (group.source_scope === 'selected') {
    group.subscription_ids.forEach((id) => {
      if (!subscriptionsById.has(id)) {
        issues.push({
          type: 'missing-subscription',
          subscription_id: id,
          label: id,
        })
      }
    })
  }

  const matchField = group.match_field ?? 'all'
  const exceptions: NonNullable<NodeGroupResolution['exceptions']> = []
  const result: NodeGroupResolution = { nodes, issues }
  const keyOf = (member: App.NodeGroupMember) =>
    nodeGroupNodeKey(member.subscription_id, member.node_id)
  const pinned = new Map((group.pinned_members ?? []).map((member) => [keyOf(member), member]))
  const excluded = new Map((group.excluded_members ?? []).map((member) => [keyOf(member), member]))
  const full = () => group.max_nodes > 0 && nodes.length >= group.max_nodes
  for (const [key, member] of new Map([...pinned, ...excluded])) {
    const subscription = subscriptionsById.get(member.subscription_id)
    const proxy = subscription && findProxy(subscription, member.node_id)
    const label = proxy?.tag || member.last_known_tag || member.node_id
    let status: (typeof exceptions)[number]['status']
    if (excluded.has(key) && pinned.has(key)) status = 'conflict'
    else if (subscription && (subscription.disabled || !sourceIds.has(subscription.id)))
      status = 'inactive'
    else if (!subscription || !proxy) status = 'missing'
    else if (excluded.has(key)) status = 'excluded'
    else if (full()) status = 'overflow'
    else {
      const value = getMatchValue(matchField, subscription, proxy)
      status = (include && !include.test(value)) || exclude?.test(value) ? 'override' : 'pinned'
      nodes.push({ key, subscription, proxy, pinned: true })
      seen.add(key)
    }
    exceptions.push({ key, member, label, status })
  }
  if (exceptions.length) result.exceptions = exceptions
  if (full()) return result
  for (const subscription of subscriptions) {
    if (subscription.disabled || !sourceIds.has(subscription.id)) continue
    for (const proxy of subscription.proxies) {
      if (excluded.has(nodeGroupNodeKey(subscription.id, proxy.id))) continue
      const text = getMatchValue(matchField, subscription, proxy)
      if (include && !include.test(text)) continue
      if (exclude?.test(text)) continue
      addNode(subscription, proxy, { field: matchField, value: text })
      if (full()) return result
    }
  }

  return result
}

export const getNodeGroupDependencies = (
  groupId: string,
  profiles: App.Profile[],
  nodeGroups: Pick<App.NodeGroup, 'id' | 'name' | 'pre_proxy_group_id'>[] = [],
): NodeGroupDependency[] => {
  const byId = new Map(nodeGroups.map((group) => [group.id, group]))
  return profiles.flatMap((profile) =>
    profile.outbounds.flatMap((outbound) => {
      if (
        outbound.outbounds.some((member) => member.type === 'NodeGroup' && member.id === groupId)
      ) {
        return [
          {
            profileId: profile.id,
            profileName: profile.name,
            outboundId: outbound.id,
            outboundName: outbound.tag,
          },
        ]
      }
      if (!nodeGroups.length || outbound.pre_proxy_override) return []
      for (const member of outbound.outbounds) {
        if (member.type !== 'NodeGroup') continue
        const reachable = collectNodeGroupReachableIds([member.id], nodeGroups)
        if (reachable.has(groupId)) {
          return [
            {
              profileId: profile.id,
              profileName: profile.name,
              outboundId: outbound.id,
              outboundName: outbound.tag,
              viaGroupName: byId.get(member.id)?.name || member.tag || member.id,
            },
          ]
        }
      }
      return []
    }),
  )
}

export const removeNodeGroupReferences = (groupId: string, profiles: App.Profile[]) => {
  let removed = 0
  profiles.forEach((profile) => {
    const emptiedGeneratedIds = new Set<string>()
    profile.outbounds.forEach((outbound) => {
      const next = outbound.outbounds.filter((member) => {
        const match = member.type === 'NodeGroup' && member.id === groupId
        if (match) removed += 1
        return !match
      })
      if (next.length !== outbound.outbounds.length) outbound.outbounds = next
      if (outbound.source_node_group === groupId) {
        delete outbound.source_node_group
        delete outbound.source_node_group_role
        if (outbound.outbounds.length === 0) emptiedGeneratedIds.add(outbound.id)
      }
    })
    if (emptiedGeneratedIds.size) {
      for (const ref of outboundReferences(profile)) {
        if (emptiedGeneratedIds.has(ref.id)) ref.clear()
      }
      profile.outbounds = profile.outbounds.filter(
        (outbound) => !emptiedGeneratedIds.has(outbound.id),
      )
    }
  })
  return removed
}

/** Resolve structural dependencies, not just currently matched nodes: a rename,
 * enable/disable or a newly added subscription can change a dynamic group's matches. */
export const profileUsesSubscription = (
  profile: Pick<App.Profile, 'outbounds'>,
  subscriptionId: string,
  nodeGroups: App.NodeGroup[],
) => {
  const byId = new Map(nodeGroups.map((group) => [group.id, group]))
  const groupUsesSubscription = (group: App.NodeGroup) => {
    if (group.mode === 'manual')
      return group.members.some((node) => node.subscription_id === subscriptionId)
    return group.source_scope === 'all' || group.subscription_ids.includes(subscriptionId)
  }
  return profile.outbounds.some((outbound) =>
    outbound.outbounds.some((member) => {
      if (member.type === 'Subscription') return member.id === subscriptionId
      if (member.type === subscriptionId) return true
      if (member.type !== 'NodeGroup') return false
      const ids = outbound.pre_proxy_override
        ? new Set([member.id])
        : collectNodeGroupReachableIds([member.id], nodeGroups)
      for (const id of ids) {
        const group = byId.get(id)
        if (group && groupUsesSubscription(group)) return true
      }
      return false
    }),
  )
}
