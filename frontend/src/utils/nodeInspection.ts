import sha256 from 'crypto-js/sha256'

import { extractSubscriptionConfig, stripSubscriptionMetadata } from './subscriptionConfig'

// Sort object keys at every level. Preserve array order and all nested identity fields.
export const canonical = (value: unknown) =>
  JSON.stringify(value, (_, v) =>
    v && typeof v === 'object' && !Array.isArray(v)
      ? Object.fromEntries(
          Object.keys(v)
            .sort()
            .map((k) => [k, v[k]]),
        )
      : v,
  )

type Severity = 'error' | 'warning' | 'duplicate' | 'unknown'
export interface Finding {
  code: string
  severity: Severity
  subscriptionId: string
  nodeId?: string
  field?: string
  relatedIds?: string[]
  comparison?: { name: string; different: boolean }[]
  canExclude: boolean
}
const required: Record<string, string[]> = {
  shadowsocks: ['method', 'password'],
  vless: ['uuid'],
  vmess: ['uuid'],
  trojan: ['password'],
  hysteria2: ['password'],
  tuic: ['uuid', 'password'],
  http: [],
  socks: [],
  anytls: ['password'],
  ssh: ['user'],
  shadowtls: [],
  hysteria: [],
}
// Do not echo arbitrary JSON keys (including authentication headers) into the UI.
const comparable = new Set([
  'tag',
  'type',
  'server',
  'server_port',
  'uuid',
  'password',
  'method',
  'username',
  'tls',
  'transport',
  'flow',
  'network',
  'detour',
  'domain_resolver',
  'multiplex',
  'obfs',
  'security',
  'alter_id',
])
export function fieldDifferences(a: Recordable, b: Recordable) {
  const left = stripSubscriptionMetadata(a),
    right = stripSubscriptionMetadata(b)
  const fields = new Map<string, boolean>()
  for (const k of new Set([...Object.keys(left), ...Object.keys(right)])) {
    const name = comparable.has(k) ? k : '…'
    fields.set(name, !!fields.get(name) || canonical(left[k]) !== canonical(right[k]))
  }
  return [...fields].map(([name, different]) => ({ name, different }))
}

function counts(keys: string[]) {
  const map = new Map<string, number>()
  for (const key of keys) map.set(key, (map.get(key) ?? 0) + 1)
  return map
}

export async function inspectNodes(
  subs: App.Subscription[],
  read: (path: string) => Promise<string>,
  signal: AbortSignal,
  progress: (done: number) => void,
) {
  const findings: Finding[] = []
  const revisions: Record<string, string> = Object.create(null)
  const buckets = new Map<string, Map<string, { finding: Finding; original: Recordable }>>()
  let done = 0
  for (const sub of subs) {
    signal.throwIfAborted()
    const fail = (code: string) =>
      findings.push({ code, severity: 'error', subscriptionId: sub.id, canExclude: false })
    let cache
    try {
      const raw = await read(sub.path)
      revisions[sub.path] = sha256(raw).toString()
      cache = extractSubscriptionConfig(JSON.parse(raw))
    } catch {
      fail('cache')
      continue
    }
    const rows = cache.outbounds
    const dns = cache.importedDns || sub.importedDns
    const dnsTags = new Set(dns?.servers.map((n) => n.tag))
    const tags = counts(rows.map((n) => n.tag))
    const metaTags = counts(sub.proxies.map((n) => n.tag)),
      ids = counts(sub.proxies.map((n) => n.id))
    const meta = new Map(sub.proxies.map((n) => [n.tag, n]))
    const targets = new Set(
      rows.flatMap((n) => [
        n.detour,
        n.default,
        ...(Array.isArray(n.outbounds) ? n.outbounds : []),
      ]),
    )
    const dnsTargets = new Set(dns?.servers.flatMap((n) => [n.endpoint, n.detour]))
    if (rows.length !== sub.proxies.length) fail('metadata')
    for (const n of rows) {
      if (done++ % 100 === 0) {
        progress(done - 1)
        await new Promise((resolve) => setTimeout(resolve, 0))
      }
      signal.throwIfAborted()
      const m = meta.get(n.tag)
      if (tags.get(n.tag) !== 1 || metaTags.get(n.tag) !== 1) {
        fail(tags.get(n.tag) !== 1 || metaTags.has(n.tag) ? 'tag' : 'metadata')
        continue
      }
      if (!m?.id || ids.get(m.id) !== 1 || m.type !== n.type || m.kind !== n._gui_kind) {
        fail('metadata')
        continue
      }
      const base = { subscriptionId: sub.id, nodeId: m.id, canExclude: !m.kind }
      function add(code: string, severity: Severity, field?: string) {
        findings.push({ ...base, code, severity, field })
      }
      if (m.kind) {
        add('endpoint', 'unknown')
        continue
      }
      if (targets.has(n.tag)) add('referenced', 'warning')
      if (dnsTargets.has(n.tag)) add('dnsRef', 'warning')
      if (!Object.hasOwn(required, n.type)) {
        add('protocol', 'unknown')
        continue
      }
      for (const k of ['server', ...required[n.type]!]) {
        if (typeof n[k] !== 'string' || !n[k].trim()) add('required', 'error', k)
      }
      if (!Number.isInteger(n.server_port) || n.server_port < 1 || n.server_port > 65535) {
        if (
          !(
            ['hysteria', 'hysteria2'].includes(n.type) &&
            Array.isArray(n.server_ports) &&
            n.server_ports.length
          )
        )
          add('port', 'error', 'server_port')
      }
      if (n.tls?.insecure === true) add('insecure', 'warning', 'tls.insecure')
      if (n.tls?.enabled === false && (n.tls?.reality?.enabled || n.tls?.utls?.enabled))
        add('tls', 'error', 'tls')
      if (n.detour === n.tag) add('self', 'error', 'detour')
      else if (n.detour && !tags.has(n.detour)) add('dependency', 'warning', 'detour')
      const resolver =
        typeof n.domain_resolver === 'string' ? n.domain_resolver : n.domain_resolver?.server
      if (resolver && !dnsTags.has(resolver)) add('dependency', 'warning', 'domain_resolver')
      const value = stripSubscriptionMetadata(n)
      delete value.tag
      const data = canonical(value)
      const digest = sha256(data).toString()
      const bucket =
        buckets.get(digest) ?? new Map<string, { finding: Finding; original: Recordable }>()
      buckets.set(digest, bucket)
      const initial = bucket.get(data)
      const similar = !!(n.detour || n.domain_resolver || dns || sub.outboundDns?.length)
      const row: Finding = { ...base, severity: 'duplicate', code: similar ? 'similar' : 'same' }
      if (!initial) {
        bucket.set(data, { finding: row, original: n })
        continue
      }
      const first = initial.finding
      row.comparison = fieldDifferences(initial.original, n)
      first.comparison ??= row.comparison
      if (similar || first.subscriptionId !== sub.id) first.code = 'similar'
      if (!first.relatedIds) {
        first.relatedIds = []
        findings.push(first)
      }
      first.relatedIds.push(JSON.stringify([sub.id, m.id]))
      row.code = first.code
      row.relatedIds = [JSON.stringify([first.subscriptionId, first.nodeId])]
      findings.push(row)
    }
  }
  signal.throwIfAborted()
  progress(done)
  return { findings, revisions }
}

// Reports deliberately omit arbitrary tags, source paths, server details and all digests.
export const inspectionReport = (items: Finding[]) =>
  JSON.stringify(
    items.map(({ code, severity, field, subscriptionId, nodeId }) => ({
      code,
      severity,
      field,
      subscriptionId,
      nodeId,
    })),
    null,
    2,
  )
