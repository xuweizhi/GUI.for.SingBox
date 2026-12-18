import { parseDocument } from 'yaml'

import { defaultProfileScript } from '@/constant/defaultProfileScript'
import { RulesetType, RuleType } from '@/enums/kernel'

import { tunSetFields, tunSetOwner, type TunSetField } from './inbounds'

type Section = 'route' | 'dns' | 'inbounds'
type Input = Pick<App.Profile, 'route' | 'dns'> &
  Partial<Pick<App.Profile, 'id' | 'script' | 'mixin' | 'native' | 'inbounds'>>
type Key = string | number
interface Position {
  profileId: string
  section: Section
  ruleId: string
  index: number
  active: boolean
  path: string
}
export interface RulesetReference extends Position {
  kind: 'id' | 'tag'
  value: string
  definitionId?: string
  keys: Key[]
}
export type ReferenceProblem = Position & {
  reason:
    | 'missingReference'
    | 'ambiguousReference'
    | 'emptyTag'
    | 'duplicateTag'
    | 'invalidInline'
    | 'analysisLimit'
  value: string
  deferred?: boolean
}

const sections = ['route', 'dns'] as const
const record = (v: unknown): v is Record<string, unknown> =>
  !!v && typeof v === 'object' && !Array.isArray(v)
const fieldPath = (prefix: string, keys: Key[]) =>
  prefix + keys.map((k) => (typeof k === 'number' ? '[' + k + ']' : '.' + k)).join('')

function walkTags(
  tags: unknown,
  budget: { remaining: number },
  visit: (value: string, keys: Key[]) => void,
  keys: Key[],
  allowEmpty = false,
) {
  if (tags === undefined) return
  const list = Array.isArray(tags) ? tags : [tags]
  if (!allowEmpty && !list.length) throw new Error('invalidInline')
  for (let i = 0; i < list.length; i++) {
    if (--budget.remaining < 0) throw new RangeError('analysisLimit')
    const tag = list[i]
    if (typeof tag !== 'string' || !tag.trim()) throw new Error('invalidInline')
    visit(tag, Array.isArray(tags) ? [...keys, i] : keys)
  }
}

// Traverse only the matching grammar, never arbitrary plugin data, action
// arguments or rule-set definitions. Use the same limits as the Go reader.
function walkMatch(
  node: unknown,
  budget: { remaining: number },
  visit: (value: string, keys: Key[]) => void,
  keys: Key[] = [],
  field: 'rule_set' | 'inbound' = 'rule_set',
): void {
  if (--budget.remaining < 0 || keys.length > 128) throw new RangeError('analysisLimit')
  if (!record(node)) throw new Error('invalidInline')
  walkTags(node[field], budget, visit, [...keys, field])
  if (node.rules !== undefined) {
    if (!Array.isArray(node.rules)) throw new Error('invalidInline')
    node.rules.forEach((child, i) => walkMatch(child, budget, visit, [...keys, 'rules', i], field))
  }
}

const addDefinition = (
  index: Map<string, App.ProfileRuleSet[]>,
  key: string,
  def: App.ProfileRuleSet,
) => {
  const group = index.get(key) ?? []
  group.push(def)
  index.set(key, group)
}

export function inspectRulesets(p: Input, deferExternal = false) {
  const references: RulesetReference[] = []
  const problems: ReferenceProblem[] = []
  const ids = new Map<string, App.ProfileRuleSet[]>()
  const tags = new Map<string, App.ProfileRuleSet[]>()
  const budget = { remaining: 50000 }
  let uncertain = false
  const extensions = !!(
    deferExternal ||
    p.mixin?.config?.trim() ||
    (p.script?.code?.trim() && p.script.code.trim() !== defaultProfileScript.trim())
  )
  const profileId = p.id || ''
  for (const [index, def] of (p.route?.rule_set ?? []).entries()) {
    const at: Position = {
      profileId,
      section: 'route',
      index,
      ruleId: '',
      active: true,
      path: `route.rule_set[${index}]`,
    }
    if (!def.tag?.trim())
      problems.push({ ...at, reason: 'emptyTag', value: '', path: at.path + '.tag' })
    else if (tags.has(def.tag))
      problems.push({ ...at, reason: 'duplicateTag', value: def.tag, path: at.path + '.tag' })
    if (!def.id || ids.has(def.id))
      problems.push({ ...at, reason: 'ambiguousReference', value: def.id, path: at.path + '.id' })
    addDefinition(ids, def.id, def)
    addDefinition(tags, def.tag, def)
  }
  const add = (base: Position, kind: RulesetReference['kind'], value: string, keys: Key[]) => {
    const found = (kind === 'tag' ? tags : ids).get(value)
    const at = { ...base, path: fieldPath(base.path, keys) }
    const definitionId = found?.length === 1 ? found[0]!.id : undefined
    references.push({ ...at, kind, value, keys, definitionId })
    if (!definitionId)
      problems.push({
        ...at,
        reason: found?.length ? 'ambiguousReference' : 'missingReference',
        value,
        deferred: !found && kind === 'tag' && extensions,
      })
  }
  for (const [index, inbound] of (p.inbounds ?? []).entries()) {
    if (inbound.type !== 'tun') continue
    const base: Position = {
      profileId,
      section: 'inbounds',
      index,
      ruleId: inbound.id,
      active: inbound.enable !== false,
      path: `inbounds[${index}]`,
    }
    for (const field of tunSetFields) {
      try {
        walkTags(
          tunSetOwner(inbound, field)?.[field],
          budget,
          (value, keys) => add(base, 'tag', value, keys),
          [field],
          true,
        )
      } catch (error) {
        uncertain = true
        problems.push({
          ...base,
          path: base.path + '.' + field,
          reason: error instanceof RangeError ? 'analysisLimit' : 'invalidInline',
          value: '',
        })
        if (budget.remaining < 0) return { references, problems, uncertain }
      }
    }
  }
  for (const section of sections) {
    for (const [index, rule] of (p[section]?.rules ?? []).entries()) {
      if (rule.type !== RuleType.Inline && rule.type !== RuleType.RuleSet) continue
      const base: Position = {
        profileId,
        section,
        index,
        ruleId: rule.id,
        active: rule.enable !== false,
        path: `${section}.rules[${index}]`,
      }
      try {
        if (rule.type === RuleType.RuleSet) {
          const list = rule.payload.split(',')
          if ((budget.remaining -= list.length) < 0) throw new RangeError('analysisLimit')
          list.forEach((v, i) => add(base, 'id', v.trim(), ['payload', i]))
        } else {
          walkMatch(JSON.parse(rule.payload), budget, (value, keys) =>
            add(base, 'tag', value, keys),
          )
        }
      } catch (error) {
        uncertain = true
        problems.push({
          ...base,
          reason: error instanceof RangeError ? 'analysisLimit' : 'invalidInline',
          value: '',
        })
        if (budget.remaining < 0) return { references, problems, uncertain }
      }
    }
  }
  return { references, problems, uncertain }
}

export const rulesetIssues = (p: Input, deferExternal = false) =>
  inspectRulesets(p, deferExternal).problems.filter((v) => v.active && !v.deferred)

export function validateFinalRulesets(config: Record<string, any>) {
  const tags = new Set<string>()
  const definitions = config.route?.rule_set ?? []
  if (!Array.isArray(definitions)) throw new Error('route.rule_set: invalidInline')
  for (const [index, def] of definitions.entries()) {
    const tag = def?.tag
    if (typeof tag !== 'string' || !tag.trim())
      throw new Error(`route.rule_set[${index}].tag: emptyTag`)
    if (tags.has(tag)) throw new Error(`route.rule_set[${index}].tag: duplicateTag ${tag}`)
    tags.add(tag)
  }
  const budget = { remaining: 50000 }
  const check = (prefix: string) => (tag: string, keys: Key[]) => {
    if (!tags.has(tag)) throw new Error(fieldPath(prefix, keys) + ': missingReference ' + tag)
  }
  const inbounds = config.inbounds ?? []
  if (!Array.isArray(inbounds)) throw new Error('inbounds: invalidInline')
  for (const [index, inbound] of inbounds.entries()) {
    if (inbound?.type !== 'tun') continue
    const prefix = `inbounds[${index}]`
    for (const field of tunSetFields) {
      try {
        walkTags(inbound[field], budget, check(prefix), [field], true)
      } catch (error) {
        if (error instanceof Error && error.message.startsWith(prefix)) throw error
        throw new Error(
          prefix +
            '.' +
            field +
            ': ' +
            (error instanceof RangeError ? 'analysisLimit' : 'invalidInline'),
        )
      }
    }
  }
  for (const section of sections) {
    const rows = config[section]?.rules ?? []
    if (!Array.isArray(rows)) throw new Error(section + '.rules: invalidInline')
    for (const [index, row] of rows.entries()) {
      const prefix = `${section}.rules[${index}]`
      try {
        walkMatch(row, budget, check(prefix))
      } catch (error) {
        if (error instanceof Error && error.message.startsWith(prefix)) throw error
        throw new Error(
          prefix + ': ' + (error instanceof RangeError ? 'analysisLimit' : 'invalidInline'),
        )
      }
    }
  }
}

// Keep the exact original spelling of every unrelated token (including
// large integers, escapes and extension fields). JSON.parse alone loses it.
function replaceInline(
  text: string,
  refs: Pick<RulesetReference, 'value' | 'keys' | 'path'>[],
  tag: string,
) {
  const doc = parseDocument(text, { schema: 'json', uniqueKeys: true })
  if (doc.errors.length) throw new Error('invalidInline')
  const edits = refs
    .map((ref) => {
      const node = doc.getIn(ref.keys, true) as { range?: number[] } | undefined
      const start = node?.range?.[0],
        end = node?.range?.[1]
      if (
        start === undefined ||
        end === undefined ||
        JSON.parse(text.slice(start, end)) !== ref.value
      )
        throw new Error(ref.path)
      return { start, end }
    })
    .sort((a, b) => a.start - b.start)
  const chunks: string[] = []
  const encoded = JSON.stringify(tag)
  let offset = 0
  for (const { start, end } of edits) {
    if (start < offset || end <= start) throw new Error('invalidInline')
    chunks.push(text.slice(offset, start), encoded)
    offset = end
  }
  chunks.push(text.slice(offset))
  const updated = chunks.join('')
  JSON.parse(updated)
  return updated
}

export function draftRulesetChange(
  p: Input,
  id: string,
  edit: { definition: App.ProfileRuleSet } | { replaceWith?: string },
) {
  const defs = p.route.rule_set
  const old = defs.find((d) => d.id === id)
  if (!old || defs.filter((d) => d.id === id || d.tag === old.tag).length !== 1)
    throw new Error('ambiguousReference')
  const deleting = !('definition' in edit)
  const next = deleting ? defs.find((d) => d.id === edit.replaceWith) : edit.definition
  if ((!deleting && next?.id !== id) || (deleting && edit.replaceWith && (!next || next.id === id)))
    throw new Error('missingReference')
  if (next && defs.filter((d) => d.id === next.id).length !== 1)
    throw new Error('ambiguousReference')
  if (next && (!next.tag.trim() || defs.some((d) => d.id !== next.id && d.tag === next.tag)))
    throw new Error('duplicateTag')
  const { references, uncertain } = inspectRulesets(p)
  if (uncertain && (deleting || old.tag !== next?.tag)) throw new Error('invalidInline')
  const relevant = references.filter((ref) => ref.definitionId === id)
  if (relevant.length && !next) throw new Error(relevant[0]!.path)
  const groups = new Map<string, RulesetReference[]>()
  for (const ref of relevant) {
    const key = ref.section + '-' + ref.index
    const group = groups.get(key) ?? []
    group.push(ref)
    groups.set(key, group)
  }
  const updates: (() => void)[] = []
  const replacement = next?.tag
  for (const refs of groups.values()) {
    const at = refs[0]!
    const { section, index } = at
    if (section === 'inbounds') {
      if (!replacement || old.tag === replacement) continue
      const inbound = p.inbounds![index]!
      for (const field of new Set(refs.map((r) => r.keys[0] as TunSetField))) {
        const value = tunSetOwner(inbound, field)![field]
        const updated = Array.isArray(value)
          ? value.map((v) => (v === old.tag ? replacement : v))
          : replacement
        updates.push(() => {
          tunSetOwner(p.inbounds![index]!, field)![field] = updated
        })
      }
      continue
    }
    const row = p[section].rules[index]!
    if (at.kind === 'tag' && old.tag !== replacement) {
      const payload = replaceInline(row.payload, refs, replacement!)
      updates.push(() => {
        p[section].rules[index]!.payload = payload
      })
    }
    if (at.kind === 'id' && deleting) {
      const payload = row.payload
        .split(',')
        .map((key) => (key.trim() === id ? next!.id : key))
        .join(',')
      updates.push(() => {
        p[section].rules[index]!.payload = payload
      })
    }
  }
  const version = () => JSON.stringify([p.route, p.dns, p.inbounds])
  const baseline = version()
  const definition = next && { ...next }
  return {
    references: relevant,
    apply: () => {
      if (baseline !== version()) throw new Error('editConflict')
      // Hydration may replace objects with equal values between preview and
      // confirmation. Apply to the current rows identified by the snapshot.
      const currentDefs = p.route.rule_set
      const position = currentDefs.findIndex((d) => d.id === id)
      if (position < 0) throw new Error('editConflict')
      for (const update of updates) update()
      if (deleting) currentDefs.splice(position, 1)
      else currentDefs.splice(position, 1, definition!)
    },
  }
}

export function rulesetDeletionImpact(profile: App.Profile, resourceID: string) {
  const removed = new Set(
    profile.route.rule_set
      .filter(
        (def) => def.type === RulesetType.Local && !def.native_path && def.path === resourceID,
      )
      .map((def) => def.id),
  )
  const { references, uncertain, problems } = inspectRulesets(profile)
  const refs = references.filter((r) => r.definitionId && removed.has(r.definitionId))
  const affected = new Set(
    refs.map((r) =>
      r.section === 'inbounds' ? profile.inbounds[r.index]! : profile[r.section].rules[r.index]!,
    ),
  )
  const disabled = [...affected].filter(
    (row) =>
      row.enable &&
      row.type === RuleType.RuleSet &&
      row.payload.split(',').every((id) => removed.has(id.trim())),
  ).length
  const blocked =
    removed.size > 0 &&
    (uncertain ||
      refs.some((r) => r.kind === 'tag') ||
      problems.some((r) => r.reason === 'ambiguousReference' || r.reason === 'duplicateTag'))
  return { removed, refs, blocked, disabled, affected: affected.size }
}

export function editInboundReference(
  p: Pick<App.Profile, 'inbounds' | 'route' | 'dns'>,
  id: string,
  tag?: string,
) {
  const current = p.inbounds.find((row) => row.id === id)
  if (
    !current ||
    p.inbounds.some(
      (row) => row !== current && (row.id === id || row.tag === current.tag || row.tag === tag),
    ) ||
    (tag !== undefined && !tag.trim())
  )
    throw new Error('ambiguous')
  if (tag === current.tag) return
  const updates: { row: App.Rule | App.DnsRule; payload: string }[] = []
  const budget = { remaining: 50000 }
  for (const section of sections) {
    for (const [i, row] of p[section].rules.entries()) {
      if (
        !tag &&
        row.type === RuleType.Inbound &&
        row.payload.split(',').some((key) => key.trim() === id)
      )
        throw new Error('referenced')
      if (row.type !== RuleType.Inline) continue
      const refs: Pick<RulesetReference, 'keys' | 'path' | 'value'>[] = []
      walkMatch(
        JSON.parse(row.payload),
        budget,
        (value, keys) => {
          if (value === current.tag)
            refs.push({ value, keys, path: fieldPath(`${section}.rules[${i}]`, keys) })
        },
        [],
        'inbound',
      )
      if (!refs.length) continue
      if (!tag) throw new Error('referenced')
      updates.push({ row, payload: replaceInline(row.payload, refs, tag) })
    }
  }
  for (const { row, payload } of updates) row.payload = payload
  if (tag) current.tag = tag
  else p.inbounds.splice(p.inbounds.indexOf(current), 1)
}
