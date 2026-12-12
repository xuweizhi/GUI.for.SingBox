import { CommonServiceRulesetPresets } from '@/constant/profilePresets'
import { Outbound, RuleAction, RuleType, RulesetType } from '@/enums/kernel'

const domainTypes = new Set<App.Rule['type']>([
  RuleType.Domain,
  RuleType.DomainKeyword,
  RuleType.DomainSuffix,
  RuleType.DomainRegex,
])

export function isDomainService(
  type: App.Rule['type'],
  payload: string,
  sets: App.ProfileRuleSet[],
) {
  if (!payload || payload.split(',').some((entry) => !entry.trim())) return false
  if (domainTypes.has(type)) return true
  return (
    type === RuleType.RuleSet &&
    payload.split(',').every((id) => {
      const set = sets.find((item) => item.id === id)
      return (
        set?.type === RulesetType.Remote &&
        !!set.tag &&
        CommonServiceRulesetPresets.some(
          (item) => item.domainOnly && item.url === set.url && item.format === set.format,
        )
      )
    })
  )
}

export function compileServiceDns(
  rules: App.Rule[],
  sets: App.ProfileRuleSet[],
  servers: App.DnsServerConfig[],
  outbounds: App.Outbound[],
) {
  const compiled: Recordable[] = []
  const first = new Map<string, string>()
  const seen = new Set<string>()
  const conflicts: string[] = []
  for (const rule of rules) {
    const id = rule.service_dns_server_id
    if (!id || !rule.enable || rule.action !== RuleAction.Route) continue
    if (
      outbounds.some(
        (outbound) => outbound.id === rule.outbound && outbound.type === Outbound.Block,
      )
    )
      continue
    const server = servers.find((item) => item.id === id)?.tag
    if (!server) throw new Error('DNS server not found for routing rule ' + rule.id + ': ' + id)
    if (rule.invert || !isDomainService(rule.type, rule.payload, sets))
      throw new Error('Unsupported service DNS condition: ' + rule.id)
    const values = rule.payload
      .split(',')
      .map((value) =>
        rule.type === RuleType.RuleSet ? sets.find((set) => set.id === value)!.tag : value,
      )
    const condition = JSON.stringify([rule.type, [...new Set(values)].sort()])
    const key = JSON.stringify([condition, server])
    if (seen.has(key)) continue
    seen.add(key)
    if (first.has(condition)) conflicts.push(rule.id)
    else first.set(condition, server)
    compiled.push({
      action: RuleAction.Route,
      [rule.type]: rule.type === RuleType.RuleSet || values.length > 1 ? values : values[0],
      server,
    })
  }
  return { rules: compiled, conflicts }
}
