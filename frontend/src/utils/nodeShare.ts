import { buildSingBoxOutbound, parseCustomNodeUri } from './customNode'
import { canonical } from './nodeInspection'
import { stripSubscriptionMetadata } from './subscriptionConfig'

export const utf8Base64 = (value: string) =>
  btoa(Array.from(new TextEncoder().encode(value), (b) => String.fromCharCode(b)).join(''))

function normalized(input: Recordable) {
  const n = stripSubscriptionMetadata(input)
  if (n.type === 'vmess') {
    if (n.security === undefined) n.security = 'auto'
    if (n.alter_id === undefined) n.alter_id = 0
  }
  if (n.tls?.insecure === false) {
    n.tls = { ...n.tls }
    delete n.tls.insecure
  }
  if (n.tls?.enabled === false && Object.keys(n.tls).length === 1) delete n.tls
  return canonical(n)
}

function encode(n: Recordable) {
  const host = n.server.includes(':') ? '[' + n.server + ']' : n.server
  const addr = '@' + host + ':' + n.server_port
  const name = '#' + encodeURIComponent(n.tag)
  const tls = n.tls || {},
    tr = n.transport || {}
  const httpHost = tr.headers?.Host || (Array.isArray(tr.host) ? tr.host[0] : tr.host)
  if (n.type === 'shadowsocks') {
    const user = utf8Base64(n.method + ':' + n.password)
      .replace(/\+/g, '-')
      .replace(/\//g, '_')
      .replace(/=+$/, '')
    return 'ss://' + user + addr + name
  }
  if (n.type === 'vmess')
    return (
      'vmess://' +
      utf8Base64(
        JSON.stringify({
          v: '2',
          ps: n.tag,
          add: n.server,
          port: String(n.server_port),
          id: n.uuid,
          aid: String(n.alter_id ?? 0),
          scy: n.security ?? 'auto',
          tls: tls.enabled ? 'tls' : '',
          sni: tls.server_name,
          fp: tls.utls?.fingerprint,
          skipCertVerify: tls.insecure,
          net: tr.type || 'tcp',
          path: tr.path || tr.service_name,
          host: httpHost,
        }),
      )
    )
  const params = new URLSearchParams()
  if (n.type !== 'hysteria2') {
    params.set('security', tls.reality?.enabled ? 'reality' : tls.enabled ? 'tls' : 'none')
    if (n.type === 'vless') params.set('encryption', 'none')
  }
  for (const [key, value] of Object.entries({
    sni: tls.server_name,
    fp: tls.utls?.fingerprint,
    pbk: tls.reality?.public_key,
    sid: tls.reality?.short_id,
    flow: n.flow,
    type: tr.type,
    host: httpHost,
    path: tr.path,
    serviceName: tr.service_name,
    obfs: n.obfs?.type,
    'obfs-password': n.obfs?.password,
  }))
    if (value) params.set(key, String(value))
  if (tls.insecure) params.set(n.type === 'hysteria2' ? 'insecure' : 'allowInsecure', '1')
  return (
    n.type +
    '://' +
    encodeURIComponent(n.type === 'vless' ? n.uuid : n.password) +
    addr +
    (params.size ? '?' + params.toString() : '') +
    name
  )
}

export type ShareResult =
  | { uri: string }
  | { reason: 'unsupported_fields' | 'requires_dependencies' | 'unsupported_protocol' | 'metadata' }
export function shareNode(n: Recordable, importedDns = false): ShareResult {
  if (importedDns || n._gui_kind || 'detour' in n || 'domain_resolver' in n)
    return { reason: 'requires_dependencies' }
  if (!['shadowsocks', 'vless', 'vmess', 'trojan', 'hysteria2'].includes(n.type))
    return { reason: 'unsupported_protocol' }
  try {
    const uri = encode(n)
    const parsed = parseCustomNodeUri(uri)
    if (parsed.ok && !parsed.missingFields.length) {
      const checked = buildSingBoxOutbound(parsed.draft)
      if (checked.ok && normalized(checked.outbound) === normalized(n)) return { uri }
    }
  } catch {
    /* Malformed input must never leak into errors or logs. */
  }
  return { reason: 'unsupported_fields' }
}

export function downloadLocal(name: string, content: string) {
  const href = URL.createObjectURL(new Blob([content], { type: 'text/plain;charset=utf-8' }))
  const a = document.createElement('a')
  a.href = href
  a.download = name
  try {
    a.click()
  } finally {
    setTimeout(() => URL.revokeObjectURL(href), 0)
  }
}
