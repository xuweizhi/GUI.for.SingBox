import { isValidIPv4, isValidIPv6 } from './is'
import { extractSubscriptionConfig, subscriptionConfigForEditing } from './subscriptionConfig'

export function parseTailscaleDocument(text: string) {
  const data = JSON.parse(text)
  const parsed = extractSubscriptionConfig(data)
  if (Array.isArray(data)) return subscriptionConfigForEditing(parsed.outbounds)
  if ('proxies' in data) throw new Error('Unsupported format')
  for (const node of data.endpoints ?? []) {
    if (node.type !== 'tailscale') continue
    if (
      node.advertise_routes != null &&
      (!Array.isArray(node.advertise_routes) ||
        node.advertise_routes.some((r: unknown) => typeof r !== 'string'))
    )
      throw new Error('Invalid route list')
    if (node.state_directory != null && typeof node.state_directory !== 'string')
      throw new Error('Invalid state directory')
  }
  return { ...data, outbounds: data.outbounds ?? [], endpoints: data.endpoints ?? [] } as Recordable
}

export function coreTailscaleCapability(output: string) {
  const version = output.match(/\bversion\s+v?(\d+)\.(\d+)(\S*)/i)
  const tags = output.match(/^Tags:\s*([^\n]*)/im)?.[1]
  const old =
    version && (Number(version[1]) < 1 || (Number(version[1]) === 1 && Number(version[2]) < 12))
  const state = old
    ? 'unsupported'
    : tags === undefined
      ? 'unknown'
      : tags.split(/[,\s]+/).includes('with_tailscale')
        ? 'supported'
        : 'unsupported'
  return { state, version: version?.[0].split(/\s+/).at(-1) ?? '' }
}

export function stateDirectory(path?: string) {
  const value = path?.trim() || 'tailscale'
  const parts: string[] = []
  for (const p of value.split('/')) {
    if (!p || p === '.') continue
    if (p === '..' && parts.length && parts.at(-1) !== '..') parts.pop()
    else parts.push(p)
  }
  return (value.startsWith('/') ? '/' : '') + parts.join('/')
}

// Compare the network bits, including compressed IPv6 literals.
function prefix(value: string) {
  const pair = /^([^/]+)\/(0|[1-9]\d{0,2})$/.exec(value)
  if (!pair) return
  const ip = pair[1]!,
    length = Number(pair[2])
  let bits = ''
  if (isValidIPv4(ip) && !ip.split('.').some((p) => p.length > 1 && p[0] === '0')) {
    bits = ip
      .split('.')
      .map((n) => Number(n).toString(2).padStart(8, '0'))
      .join('')
  } else if (isValidIPv6(ip)) {
    const parts = new URL('http://[' + ip + ']/').hostname.slice(1, -1).split('::')
    const left = parts[0] ? parts[0].split(':') : []
    const right = parts[1] ? parts[1].split(':') : []
    const groups = [...left, ...Array<string>(8 - left.length - right.length).fill('0'), ...right]
    bits = groups.map((n) => parseInt(n, 16).toString(2).padStart(16, '0')).join('')
  } else return
  if (length > bits.length) return
  return {
    id: (bits.length === 32 ? '4' : '6') + bits.slice(0, length),
    network: !bits.slice(length).includes('1'),
    length,
  }
}
export function overlaps(a: string, b: string) {
  const left = prefix(a)?.id,
    right = prefix(b)?.id
  return !!left && !!right && (left.startsWith(right) || right.startsWith(left))
}

export const routeOptions = [
  'accept_routes',
  'advertise_exit_node',
  'exit_node_allow_lan_access',
] as const
export type TailscaleDraft = ReturnType<typeof tailscaleDraft>
export function tailscaleDraft(e: Recordable | undefined, id: string) {
  return {
    tag: String(e?.tag ?? 'Tailscale'),
    state_directory: String(e?.state_directory ?? (e ? 'tailscale' : 'tailscale-' + id)),
    control_url: String(e?.control_url ?? ''),
    auth_key: String(e?.auth_key ?? ''),
    hostname: String(e?.hostname ?? ''),
    ephemeral: !!e?.ephemeral,
    accept_routes: !!e?.accept_routes,
    exit_node: String(e?.exit_node ?? ''),
    exit_node_allow_lan_access: !!e?.exit_node_allow_lan_access,
    advertise_exit_node: !!e?.advertise_exit_node,
    advertise_routes: (e?.advertise_routes as string[] | undefined)?.join('\n') ?? '',
    detour: String(e?.detour ?? ''),
  }
}

export function tailscalePreview(
  doc: Recordable,
  index: number,
  draft: TailscaleDraft,
  profileCidrs: string[] = [],
) {
  const original = doc.endpoints[index] as Recordable | undefined
  const endpoint: Recordable = { ...original, type: 'tailscale' }
  const baseline = tailscaleDraft(original, '')
  for (const k of [
    'tag',
    'state_directory',
    'hostname',
    'auth_key',
    'control_url',
    'exit_node',
    'detour',
  ] as const) {
    if (original && draft[k] === baseline[k]) continue
    const value = draft[k].trim()
    if (value) endpoint[k] = value
    else delete endpoint[k]
  }
  for (const k of ['ephemeral', ...routeOptions] as const) {
    if (original && draft[k] === baseline[k]) continue
    if (draft[k]) endpoint[k] = true
    else delete endpoint[k]
  }
  const routes = draft.advertise_routes.split(/[\s,]+/).filter(Boolean)
  if (routes.length) endpoint.advertise_routes = routes
  else if (!original || baseline.advertise_routes) delete endpoint.advertise_routes
  if (!endpoint.exit_node && draft.exit_node !== baseline.exit_node)
    delete endpoint.exit_node_allow_lan_access
  const issues: { key: string; detail: string }[] = []
  const issue = (key: string, detail = '') => issues.push({ key, detail })
  const peers: Recordable[] = [
    ...doc.outbounds,
    ...doc.endpoints.filter((_: Recordable, i: number) => i !== index),
  ]
  if (!endpoint.tag?.trim() || peers.some((p) => p.tag === endpoint.tag)) issue('tagError')
  const dir = stateDirectory(endpoint.state_directory)
  if (
    !dir ||
    dir === '/' ||
    draft.state_directory.split('/').includes('..') ||
    !draft.state_directory.trim()
  )
    issue('directoryError')
  if (endpoint.control_url) {
    try {
      const url = new URL(endpoint.control_url)
      if (
        !['https:', 'http:'].includes(url.protocol) ||
        url.username ||
        url.password ||
        url.hash ||
        url.search
      )
        issue('urlError')
    } catch {
      issue('urlError')
    }
  }
  if (endpoint.hostname && !/^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$/i.test(endpoint.hostname))
    issue('hostnameError')
  if (endpoint.exit_node && endpoint.advertise_exit_node) issue('exitError')
  const nodes = new Map(peers.map((p) => [p.tag, p]))
  const verified = new Set<string>()
  const visiting = new Set<string>()
  const detourCycle = (tag: string): boolean => {
    if (verified.has(tag)) return false
    if (tag === endpoint.tag || tag === original?.tag || visiting.has(tag)) return true
    const next = nodes.get(tag)
    if (!next) return true
    visiting.add(tag)
    if (next.detour && detourCycle(next.detour)) return true
    if (Array.isArray(next.outbounds) && next.outbounds.some(detourCycle)) return true
    visiting.delete(tag)
    verified.add(tag)
    return false
  }
  if (endpoint.detour && detourCycle(endpoint.detour)) issue('detourError')
  for (const peer of peers) {
    if (peer.type === 'tailscale' && stateDirectory(peer.state_directory) === dir)
      issue('duplicateState', peer.tag)
  }
  const warnings = new Set<string>()
  if (routes.length > 256) issue('tooMany')
  else
    routes.forEach((route, i) => {
      const net = prefix(route)
      if (!net?.network || !net.length) issue('cidrError', route)
      else {
        const match = routes.slice(0, i).find((r) => overlaps(r, route))
        if (match) issue('overlap', match + ' / ' + route)
        for (const peer of peers) {
          const list = peer.type === 'tailscale' ? peer.advertise_routes : peer.address
          if (Array.isArray(list) && list.some((r: string) => overlaps(r, route)))
            warnings.add(peer.tag + ' · ' + route)
        }
        for (const cidr of profileCidrs)
          if (overlaps(cidr, route)) warnings.add(cidr + ' · ' + route)
      }
    })
  const routing = (e: Recordable) =>
    JSON.stringify([
      !!e.accept_routes,
      !!e.advertise_exit_node,
      !!e.exit_node_allow_lan_access,
      e.exit_node || '',
      e.advertise_routes ?? [],
      e.detour || '',
    ])
  return {
    endpoint,
    issues,
    warnings: Array.from(warnings),
    dir,
    confirm: routing(original ?? {}) !== routing(endpoint) || warnings.size > 0,
  }
}

export function writeTailscaleDraft(doc: Recordable, index: number, entry: Recordable) {
  const result = JSON.parse(JSON.stringify(doc))
  const old = result.endpoints[index]?.tag
  if (index === -1) result.endpoints.push(entry)
  else result.endpoints[index] = entry
  if (old && entry.tag !== old) {
    for (const node of [...result.outbounds, ...result.endpoints, ...(result.dns?.servers ?? [])]) {
      for (const key of ['detour', 'default', 'endpoint'])
        if (node[key] === old) node[key] = entry.tag
      if (Array.isArray(node.outbounds))
        node.outbounds = node.outbounds.map((s: string) => (s === old ? entry.tag : s))
    }
  }
  return JSON.stringify(result, null, 2)
}
