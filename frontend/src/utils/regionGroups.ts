import { DefaultNodeGroup } from '@/constant/nodeGroup'
import { regionNotice, regionPresets } from '@/constant/regionPresets'

import { resolveNodeGroup, type ResolvedNodeGroupNode } from './nodeGroup'

export const regionRuleKey = (group: App.NodeGroup) =>
  JSON.stringify([
    group.mode,
    group.source_scope,
    group.source_scope === 'all' ? [] : [...new Set(group.subscription_ids)].sort(),
    group.match_field,
    group.include,
    group.exclude,
  ])

export function previewRegions(
  subscriptions: App.Subscription[],
  selected: string[] | null,
  existing: App.NodeGroup[],
) {
  const defaults = DefaultNodeGroup()
  const base: App.NodeGroup = {
    ...defaults,
    mode: 'filter',
    match_field: 'name',
    source_scope: selected === null ? 'all' : 'selected',
    subscription_ids: selected === null ? [] : [...new Set(selected)].sort(),
  }
  const all = resolveNodeGroup(base, subscriptions).nodes
  const matches = new Map<string, string[]>()
  const rows = regionPresets
    .map(({ code, flag, include }) => {
      const rule = { ...base, include, exclude: regionNotice.source }
      const nodes = resolveNodeGroup(rule, subscriptions).nodes
      for (const { key } of nodes) {
        const codes = matches.get(key) ?? []
        codes.push(code)
        matches.set(key, codes)
      }
      const key = regionRuleKey(rule)
      return {
        code,
        flag,
        rule,
        nodes,
        existing: existing.filter((group) => regionRuleKey(group) === key),
      }
    })
    .filter((row) => row.nodes.length)
  const notices: ResolvedNodeGroupNode[] = []
  const unmatched: ResolvedNodeGroupNode[] = []
  const conflicts: { node: ResolvedNodeGroupNode; codes: string[] }[] = []
  for (const node of all) {
    const codes = matches.get(node.key)
    if (!codes) (regionNotice.test(node.proxy.tag) ? notices : unmatched).push(node)
    else if (codes.length > 1) conflicts.push({ node, codes })
  }
  return { rows, conflicts, unmatched, notices, total: all.length, matched: matches.size }
}

export function regionDraft(
  row: ReturnType<typeof previewRegions>['rows'][number],
  name: string,
  excluded: Set<string>,
) {
  return {
    ...row.rule,
    id: DefaultNodeGroup().id,
    name: name.trim(),
    excluded_members: row.nodes
      .filter((node) => excluded.has(node.key))
      .map(({ subscription, proxy }) => ({
        subscription_id: subscription.id,
        node_id: proxy.id,
        last_known_tag: proxy.tag,
      })),
  }
}
