import { SystemDnsResolverTag } from '@/constant/kernel'
import { DnsServer, Outbound, RuleAction, RulesetType, RuleType } from '@/enums/kernel'

import { rulesetIssues } from './rulesetReferences'

type ReferenceProfile = Pick<
  App.Profile,
  'outbounds' | 'route' | 'dns' | 'experimental' | 'primary_proxy_outbound' | 'native'
>
type Section = 'general' | 'inbounds' | 'outbounds' | 'route' | 'dns'

export interface ProfileIssue {
  section: Section
  reason:
    | 'duplicateTag'
    | 'missingReference'
    | 'ambiguousReference'
    | 'emptyTag'
    | 'invalidInline'
    | 'analysisLimit'
  value: string
  path: string
}

interface Reference {
  id: string
  path: string
  section: Section
  active: boolean
}

export const nativeOutbounds = (native?: App.Profile['native']) => [
  ...(native?.outbounds ?? []),
  ...(native?.endpoints ?? []),
]

export function outboundIndex(
  outbounds: Pick<App.Outbound, 'id' | 'tag' | 'type'>[],
  native?: App.Profile['native'],
) {
  const entries = new Map<string, { tag: string; type: string }>()
  for (const { tag, type } of nativeOutbounds(native)) entries.set(tag, { tag, type })
  for (const entry of outbounds) entries.set(entry.id, entry)
  return entries
}

export function dnsIndex(dns: App.Dns, native?: App.Profile['native']) {
  const entries = new Map<string, string>()
  entries.set(
    SystemDnsResolverTag,
    dns.servers.find((server) => server.type === DnsServer.Local)?.tag || SystemDnsResolverTag,
  )
  native?.dnsServers?.forEach((server, i) => {
    if (server._gui_id) return
    if (!server.type) entries.set(`dns-${i}`, server.tag)
    entries.set(server.tag, server.tag)
  })
  for (const entry of dns.servers) entries.set(entry.id, entry.tag)
  return entries
}

// Native nodes store a tag, while form-backed references store a stable ID.
// A legacy raw DNS transport can also use a tag directly.
function rawDetours(p: ReferenceProfile) {
  return [
    ...nativeOutbounds(p.native),
    ...(p.native?.dnsServers ?? []).filter((s) => !s._gui_id && !s.type),
  ].filter((entry) => typeof entry.detour === 'string' && entry.detour)
}

export function renameNativeDetours(p: ReferenceProfile, from: string, to: string) {
  if (!from || from === to) return
  for (const entry of rawDetours(p)) {
    if (entry.detour === from) entry.detour = to
  }
}

// Pruning and deletion include disabled rules. Only active references affect generation.
export const outboundReferences = (p: ReferenceProfile) => {
  const refs: (Reference & { clear: () => void })[] = []
  const add = (
    id: string | undefined,
    section: Section,
    path: string,
    clear: () => void,
    active = true,
  ) => {
    if (id) refs.push({ id, section, path, clear, active })
  }
  add(p.primary_proxy_outbound, 'outbounds', 'primary_proxy_outbound', () => {
    delete p.primary_proxy_outbound
  })
  add(p.route?.final, 'route', 'route.final', () => {
    p.route.final = ''
  })
  const api = p.experimental?.clash_api
  add(api?.external_ui_download_detour, 'general', 'clash_api.external_ui_download_detour', () => {
    api.external_ui_download_detour = ''
  })
  p.route?.rules?.forEach((rule, i) => {
    if (rule.action !== RuleAction.Route || rule.type === RuleType.InsertionPoint) return
    add(
      rule.outbound,
      'route',
      `route.rules[${i}].outbound`,
      () => {
        const index = p.route.rules.indexOf(rule)
        if (index !== -1) p.route.rules.splice(index, 1)
      },
      rule.enable,
    )
  })
  p.route?.rule_set?.forEach((rs) => {
    add(
      rs.download_detour,
      'route',
      `rule_set[${rs.tag}].download_detour`,
      () => {
        rs.download_detour = ''
      },
      rs.type === RulesetType.Remote,
    )
  })
  p.dns?.servers?.forEach((server) => {
    add(server.detour, 'dns', `dns[${server.tag}].detour`, () => {
      server.detour = ''
    })
  })
  const byTag = new Map(p.outbounds.map((item) => [item.tag, item.id]))
  for (const node of rawDetours(p)) {
    add(byTag.get(node.detour), 'outbounds', `native[${node.tag}].detour`, () => {
      delete node.detour
    })
  }
  p.outbounds.forEach((outbound) => {
    add(outbound.pre_proxy, 'outbounds', `outbounds[${outbound.tag}].pre_proxy`, () => {
      outbound.pre_proxy = ''
    })
    outbound.outbounds.forEach((member) => {
      if (
        member.type !== 'Built-in' ||
        member.id === Outbound.Direct ||
        member.id === Outbound.Block
      )
        return
      add(member.id, 'outbounds', `outbounds[${outbound.tag}].outbounds`, () => {
        const index = outbound.outbounds.indexOf(member)
        if (index !== -1) outbound.outbounds.splice(index, 1)
      })
    })
  })
  return refs
}

export const dnsReferences = (p: ReferenceProfile) => {
  const refs: Reference[] = []
  const add = (id: string | undefined, section: Section, path: string, active = true) => {
    if (id) refs.push({ id, section, path, active })
  }
  add(p.route.default_domain_resolver?.server, 'route', 'route.default_domain_resolver')
  add(p.dns.final, 'dns', 'dns.final')
  p.dns.servers.forEach((s) => add(s.domain_resolver, 'dns', `dns[${s.tag}].domain_resolver`))
  p.route.rules.forEach((r, i) => {
    if (r.type === RuleType.InsertionPoint) return
    if (r.action === RuleAction.Resolve)
      add(r.server, 'route', `route.rules[${i}].server`, r.enable)
    add(r.service_dns_server_id, 'route', `route.rules[${i}].service_dns_server_id`, r.enable)
  })
  p.dns.rules.forEach((r, i) => {
    if (r.type !== RuleType.InsertionPoint && r.action === RuleAction.Route)
      add(r.server, 'dns', `dns.rules[${i}].server`, r.enable)
  })
  const nativeIds = new Map(p.native?.dnsServers?.map((s) => [s.tag, s._gui_id]))
  for (const node of nativeOutbounds(p.native)) {
    for (const key of ['domain_resolver', 'address_resolver']) {
      const ref = node[key]
      const tag = typeof ref === 'string' ? ref : ref?.server
      add(nativeIds.get(tag), 'outbounds', `outbounds[${node.tag}].${key}`)
    }
  }
  return refs
}

export const profileIssues = (p: App.Profile, deferExternal = false): ProfileIssue[] => {
  const issues: ProfileIssue[] = []
  const checkTags = (section: Section, rows: { tag: string }[]) => {
    const seen = new Map<string, number>()
    rows.forEach(({ tag }, i) => {
      const previous = seen.get(tag)
      if (!tag?.trim())
        issues.push({ section, reason: 'emptyTag', value: '', path: `${section}[${i}]` })
      else if (previous !== undefined)
        issues.push({
          section,
          reason: 'duplicateTag',
          value: tag,
          path: `${section}[${previous}], ${section}[${i}]`,
        })
      else seen.set(tag, i)
    })
  }
  checkTags(
    'inbounds',
    p.inbounds.filter((inbound) => inbound.enable),
  )
  const dns = p.dns.servers
  if (
    !dns.some((server) => server.type === DnsServer.Local) &&
    dns.some((s) => s.tag === SystemDnsResolverTag)
  )
    issues.push({
      section: 'dns',
      reason: 'duplicateTag',
      value: SystemDnsResolverTag,
      path: 'dns.servers',
    })
  checkTags('dns', dns)
  const native = nativeOutbounds(p.native)
  checkTags('outbounds', [...p.outbounds, ...native.map(({ tag }) => ({ tag }))])
  const nativeTags = new Set(native.map((node) => node.tag))
  for (const { id } of p.outbounds) {
    if (nativeTags.has(id))
      issues.push({
        section: 'outbounds',
        reason: 'ambiguousReference',
        value: id,
        path: 'outbounds',
      })
  }
  const checkIds = (section: Section, entries: { id: string }[]) => {
    const seen = new Set<string>()
    for (const { id } of entries) {
      if (!id || seen.has(id))
        issues.push({ section, reason: 'ambiguousReference', value: id, path: section })
      seen.add(id)
    }
  }
  checkIds('inbounds', p.inbounds)
  checkIds('outbounds', p.outbounds)
  checkIds('dns', dns)
  issues.push(
    ...rulesetIssues(p, deferExternal).map(({ section, reason, value, path }) => ({
      section,
      reason,
      value,
      path,
    })),
  )
  const outputs = outboundIndex(p.outbounds, p.native)
  const resolvers = dnsIndex(p.dns, p.native)
  for (const { id, section, path, active } of outboundReferences(p)) {
    if (active && !outputs.has(id))
      issues.push({ section, reason: 'missingReference', value: id, path })
  }
  for (const { id, section, path, active } of dnsReferences(p)) {
    if (active && !resolvers.has(id))
      issues.push({ section, reason: 'missingReference', value: id, path })
  }
  return issues
}
