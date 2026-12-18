import { RuleType } from '@/enums/kernel'

import { applyDnsAction, applyRouteAction, inlineRuleMatch } from './ruleActions'

type Section = 'route' | 'dns'
export interface LogicalOption {
  label: string
  value: string
}
export interface LogicalContext {
  section: Section
  inbounds: LogicalOption[]
  ruleSets: Pick<App.ProfileRuleSet, 'id' | 'tag'>[]
}
const shared = ['inbound', 'domain', 'domain_suffix', 'rule_set'] as const
const routeFields = [...shared, 'port', 'network'] as const
export type LogicalField = (typeof routeFields)[number]
export const logicalFields = (section: Section): readonly LogicalField[] =>
  section === 'route' ? routeFields : shared
export interface LogicalCondition {
  field: LogicalField
  values: string[]
  array: boolean
  invert?: boolean
}
export interface LogicalDraft {
  mode: 'and' | 'or'
  rules: LogicalCondition[]
}

const isObject = (value: unknown): value is Record<string, unknown> =>
  !!value && typeof value === 'object' && !Array.isArray(value)
const allowed = (row: Record<string, unknown>, keys: string[]) =>
  Object.keys(row).every((k) => keys.includes(k))
export function conditionOptions(field: LogicalField, context: LogicalContext) {
  if (field === 'inbound') return context.inbounds
  if (field === 'rule_set') return context.ruleSets.map((r) => ({ value: r.id, label: r.tag }))
  if (field === 'network') return ['tcp', 'udp'].map((value) => ({ value, label: value }))
}

function mapValue(options: LogicalOption[], key: 'label' | 'value', input: string) {
  const found = options.filter((o) => o[key] === input)
  if (found.length !== 1) return ''
  const result = found[0]![key === 'value' ? 'label' : 'value']
  return options.filter((o) => o[key === 'value' ? 'label' : 'value'] === result).length === 1
    ? result
    : ''
}

export function serializeLogical(draft: LogicalDraft, context: LogicalContext) {
  if (!draft.rules.length) throw new Error('emptyGroup')
  if (draft.mode !== 'and' && draft.mode !== 'or') throw new Error('mode')
  return {
    type: 'logical' as const,
    mode: draft.mode,
    rules: draft.rules.map((condition, i) => {
      const { field, array, invert } = condition
      const key = `rules[${i}].${field}`
      if (!logicalFields(context.section).includes(field) || !condition.values.length)
        throw new Error(key)
      const options = conditionOptions(field, context)
      const values = condition.values.map((value, j) => {
        const path = key + '[' + j + ']'
        if (!value.trim() || value !== value.trim()) throw new Error(path)
        if (field === 'port') {
          if (!/^\d+$/.test(value) || Number(value) < 1 || Number(value) > 65535)
            throw new Error(path)
          return Number(value)
        }
        if (options) {
          const tag = mapValue(options, 'value', value)
          if (!tag) throw new Error(path)
          return tag
        }
        return value
      })
      return {
        [field]: array || values.length > 1 ? values : values[0],
        ...(invert === undefined ? {} : { invert }),
      }
    }),
  }
}

// Never approximate a complex expression. Keeping explicit false, single-item
// arrays and separate conditions is necessary for a lossless round trip.
export function parseLogical(
  text: string,
  context: LogicalContext,
  allowEmpty = false,
): LogicalDraft | undefined {
  try {
    const raw: unknown = JSON.parse(text)
    if (
      !isObject(raw) ||
      raw.type !== 'logical' ||
      !allowed(raw, ['type', 'mode', 'rules']) ||
      (raw.mode !== 'and' && raw.mode !== 'or') ||
      !Array.isArray(raw.rules)
    )
      return
    if (!raw.rules.length) return allowEmpty ? { mode: raw.mode, rules: [] } : undefined
    const rules: LogicalCondition[] = []
    for (const row of raw.rules) {
      if (!isObject(row) || ('invert' in row && typeof row.invert !== 'boolean')) return
      const field = logicalFields(context.section).find((f) => Object.hasOwn(row, f))
      if (!field || !allowed(row, [field, 'invert'])) return
      const rawValue = row[field]
      const list = Array.isArray(rawValue) ? rawValue : [rawValue]
      const options = conditionOptions(field, context)
      const values: string[] = []
      for (const item of list) {
        if (
          field === 'port'
            ? typeof item !== 'number' || !Number.isInteger(item)
            : typeof item !== 'string'
        )
          return
        values.push(options ? mapValue(options, 'label', item) : String(item))
      }
      rules.push({
        field,
        values,
        array: Array.isArray(rawValue),
        ...('invert' in row ? { invert: row.invert as boolean } : {}),
      })
    }
    const draft: LogicalDraft = { mode: raw.mode, rules }
    const next = serializeLogical(draft, context)
    if (
      next.rules.some((row, i) =>
        Object.keys(row).some(
          (key) =>
            JSON.stringify((row as Recordable)[key]) !==
            JSON.stringify((raw.rules as Recordable[])[i]![key]),
        ),
      )
    )
      return
    return draft
  } catch {
    return
  }
}

export function startLogical(rule: App.Rule | App.DnsRule, context: LogicalContext) {
  const draft: LogicalDraft = { mode: 'and', rules: [] }
  if (rule.type === RuleType.Inline) {
    if (parseLogical(rule.payload, context, true)) return rule.payload
    if (rule.payload.trim() && rule.payload.trim() !== '{}') throw new Error('jsonOnly')
  } else if (rule.payload) {
    const field = rule.type as LogicalField
    if (!logicalFields(context.section).includes(field)) throw new Error('jsonOnly')
    const values = rule.payload.split(',').map((v) => v.trim())
    draft.rules.push({ field, values, array: values.length > 1 || field === 'rule_set' })
    return JSON.stringify(serializeLogical(draft, context), null, 2)
  }
  return JSON.stringify({ type: 'logical', ...draft }, null, 2)
}

export function logicalPreview(
  payload: string,
  rule: App.Rule | App.DnsRule,
  outbounds: LogicalOption[],
  servers: LogicalOption[],
) {
  const byId = (options: LogicalOption[]) => (id: string) =>
    options.find((o) => o.value === id)?.label
  const extra = inlineRuleMatch(payload, rule)
  if ('outbound' in rule) applyRouteAction(extra, rule, byId(outbounds), byId(servers))
  else applyDnsAction(extra, rule, byId(servers))
  return JSON.stringify(extra, null, 2)
}

export function logicalSummary(text: string, t: (key: string) => string): string | undefined {
  try {
    const node = JSON.parse(text)
    if (node?.type !== 'logical' || !Array.isArray(node.rules)) return
    if (
      !node.rules.length ||
      !allowed(node, ['mode', 'type', 'rules']) ||
      (node.mode !== 'and' && node.mode !== 'or')
    )
      return t('logicalRules.jsonOnly')
    const names: string[] = []
    for (const row of node.rules) {
      if (!isObject(row)) return t('logicalRules.jsonOnly')
      const field = routeFields.find((field) => Object.hasOwn(row, field))
      if (
        !field ||
        !allowed(row, [field, 'invert']) ||
        ('invert' in row && typeof row.invert !== 'boolean')
      )
        return t('logicalRules.jsonOnly')
      const values = [row[field]].flat()
      if (!values.length || values.some((v) => !['string', 'number'].includes(typeof v)))
        return t('logicalRules.jsonOnly')
      const description = t('kernel.rules.type.' + field) + ' ' + values.join(', ')
      names.push((row.invert ? t('logicalRules.exclude') + ' ' : '') + description)
    }
    return (
      t(node.mode === 'and' ? 'logicalRules.and' : 'logicalRules.or') + ' · ' + names.join(' · ')
    )
  } catch {
    return
  }
}
