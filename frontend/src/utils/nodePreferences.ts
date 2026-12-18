import { md5 } from 'js-md5'
import { parse } from 'yaml'

import type { IndexedSelector, SelectorIdentity, SelectorMember } from './selectorCatalog'

export type { SelectorMember, SelectorIdentity } from './selectorCatalog'

export const subscriptionNodeKey = (subscriptionId: string, nodeId: string) =>
  JSON.stringify(['subscription', subscriptionId, nodeId])

export const profileNodeKey = (profileId: string, kind: 'outbound' | 'tag', id: string) =>
  JSON.stringify([kind, profileId, id])

export const makeNodeCatalog = (
  configText: string,
  profileId: string,
  keys: Map<string, string>,
) => ({
  configDigest: md5(configText),
  profileId,
  nodes: Array.from(keys),
})

export function outboundGraph(config: Recordable) {
  return JSON.stringify([config.outbounds, config.endpoints])
}

// Identity includes the ordered detour path. A node can be reached through
// multiple pre-proxies, and each generated strategy may itself be a variant.
export function selectorIdentities(
  config: Recordable,
  keys: Map<string, string>,
  upstreams: Map<string, string>,
): SelectorIdentity[] {
  const nodes = new Map<string, Recordable>()
  for (const node of [...(config.outbounds || []), ...(config.endpoints || [])])
    nodes.set(node.tag, node)
  const makeIdentity = (tag: string): SelectorMember => {
    const kind = String(nodes.get(tag)?.type || '')
    const chain: string[] = []
    let via = nodes.get(tag)?.detour || upstreams.get(tag)
    const seen = new Set<string>([tag])
    while (via) {
      if (seen.has(via) || !keys.has(via)) return { tag, kind, key: '', chain: [] }
      seen.add(via)
      chain.push(keys.get(via)!)
      via = nodes.get(via)?.detour || upstreams.get(via)
    }
    const builtin = ['block', 'direct'].includes(tag) && nodes.get(tag)?.type === tag
    return {
      tag,
      kind,
      key: keys.get(tag) || (builtin ? JSON.stringify(['builtin', tag]) : ''),
      chain,
    }
  }
  const identities = new Map<string, SelectorMember>()
  const identity = (tag: string): SelectorMember => {
    const cached = identities.get(tag)
    if (cached) return cached
    const member = makeIdentity(tag)
    identities.set(tag, member)
    return member
  }
  return [...nodes.values()]
    .filter((n) => n.type === 'selector')
    .map((n) => ({
      ...identity(n.tag),
      members: Array.isArray(n.outbounds) ? n.outbounds.map(identity) : [],
    }))
}

export type NodeCatalog = ReturnType<typeof makeNodeCatalog> & {
  selectionVersion?: number
  selectors?: SelectorIdentity[] | IndexedSelector[]
  selectorMembers?: SelectorMember[]
  runtimeDefaults?: Record<string, string>
  runtimeDefaultKeys?: Record<string, string>
  selectionBaseDigest?: string
  retiredTags?: Record<string, string[]>
  subscriptionVersions?: Record<string, string>
  subscriptionDependencies?: string[]
  profileDigest?: string
  pending?: boolean
}

// Use the same comparison before saving and after reattaching. Maps are
// unordered. Arrays such as rules and outbound members stay ordered.
const stableJSON = (input: unknown) =>
  JSON.stringify(input, (_, value) =>
    value && typeof value === 'object' && !Array.isArray(value)
      ? Object.fromEntries(
          Object.keys(value)
            .sort()
            .map((key) => [key, value[key]]),
        )
      : value,
  )

function profileContent(profile: App.Profile) {
  const content = { ...profile, name: undefined, preset: undefined }
  const { mixin } = profile
  if (mixin) {
    try {
      // Generation reads both editor formats as YAML. A format switch alone
      // must not turn a saved rename into pending work on the next page load.
      return stableJSON({
        ...content,
        mixin: { ...mixin, format: undefined, config: parse(mixin.config) },
      })
    } catch {
      // Keep malformed drafts distinct, even when no config can be generated.
    }
  }
  return stableJSON(content)
}

export const profileFingerprint = (profile: App.Profile) => md5(profileContent(profile))

export function profileChange(previous?: App.Profile, next?: App.Profile) {
  if (!previous || !next) return 'content'
  if (stableJSON(previous) === stableJSON(next)) return 'none'
  return profileContent(previous) === profileContent(next) ? 'metadata' : 'content'
}

export const readNodeCatalog = (
  configText: string,
  catalogText: string,
): NodeCatalog | undefined => {
  try {
    const value = JSON.parse(catalogText)
    if (
      value?.configDigest === md5(configText) &&
      typeof value.profileId === 'string' &&
      Array.isArray(value.nodes) &&
      value.nodes.every(
        (entry: unknown) =>
          Array.isArray(entry) &&
          entry.length === 2 &&
          entry.every((part) => typeof part === 'string'),
      )
    )
      return value
  } catch {
    /* An older runtime can have no catalog. */
  }
}

// Existing cores may have been started before runtime tag identities were saved.
// Only attribute unambiguous subscription names. Preserve profile-native tags.
export const legacyNodeKeys = (
  profile: App.Profile | undefined,
  subscriptions: App.Subscription[],
) => {
  const matches = new Map<string, string | undefined>()
  for (const sub of subscriptions) {
    for (const proxy of sub.proxies || []) {
      if (!proxy.id) continue
      const key = subscriptionNodeKey(sub.id, proxy.id)
      for (const tag of [proxy.tag, `${proxy.tag} [${sub.name || sub.id}]`]) {
        matches.set(tag, matches.has(tag) ? undefined : key)
      }
    }
  }
  if (profile) {
    for (const entry of profile.outbounds)
      matches.set(entry.tag, profileNodeKey(profile.id, 'outbound', entry.id))
    for (const entry of [
      ...(profile.native?.outbounds || []),
      ...(profile.native?.endpoints || []),
    ])
      matches.set(entry.tag, profileNodeKey(profile.id, 'tag', entry.tag))
  }
  return matches
}

export const rememberNode = (recent: string[], key: string) =>
  [key, ...recent.filter((entry) => entry !== key)].slice(0, 30)
