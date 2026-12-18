import { RuleActionReject, RuleAction, Strategy } from '@/enums/kernel'

import { deepAssign } from './others'

type ResolveTag = (id: string) => string | undefined

// A logical group's outer action and inversion belong to the form. Never
// propagate this precedence into nested conditions or rewrite the saved JSON.
export function inlineRuleMatch(payload: string, rule: App.Rule | App.DnsRule): Recordable {
  const outer = { action: rule.action, invert: rule.invert || undefined }
  const match = JSON.parse(payload)
  if (match?.type === 'logical') {
    delete match.action
    delete match.invert
  }
  return deepAssign(outer, match)
}

// Shared between the actual generator and the combination editor's preview.
export function applyRouteAction(
  extra: Recordable,
  rule: App.Rule,
  getOutbound: ResolveTag,
  getDnsServer: ResolveTag,
) {
  if (rule.action === RuleAction.Route) {
    extra.outbound = getOutbound(rule.outbound)
  } else if (rule.action === RuleAction.RouteOptions) {
    deepAssign(extra, JSON.parse(rule.outbound))
  } else if (rule.action === RuleAction.Reject) {
    extra.method = rule.outbound || RuleActionReject.Default
  } else if (rule.action === RuleAction.Sniff) {
    if (rule.sniffer.length) {
      extra.sniffer = rule.sniffer
    }
  } else if (rule.action === RuleAction.Resolve) {
    if (rule.strategy !== Strategy.Default) {
      extra.strategy = rule.strategy
    }
    extra.server = getDnsServer(rule.server)
  }
  if (rule.invert) {
    extra.invert = true
  }
}
export function applyDnsAction(extra: Recordable, rule: App.DnsRule, getDnsServer: ResolveTag) {
  if ([RuleAction.Route, RuleAction.RouteOptions].includes(rule.action as any)) {
    rule.disable_cache && (extra.disable_cache = rule.disable_cache)
    rule.client_subnet && (extra.client_subnet = rule.client_subnet)
    if (rule.action === RuleAction.Route) {
      extra.server = getDnsServer(rule.server)
      if (rule.strategy !== Strategy.Default) {
        extra.strategy = rule.strategy
      }
    }
  }
  if ([RuleAction.RouteOptions, RuleAction.Predefined].includes(rule.action as any)) {
    deepAssign(extra, JSON.parse(rule.server))
  }
  if (rule.action === RuleAction.Reject) {
    extra.method = rule.server || RuleActionReject.Default
  }
}
