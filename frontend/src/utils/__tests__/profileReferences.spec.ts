import { createPinia, setActivePinia } from 'pinia'
import { beforeEach, expect, it, vi } from 'vitest'

import { DefaultOutbound, DefaultRouteRule } from '@/constant/profile'
import { DnsServer, RuleAction, RuleType } from '@/enums/kernel'
import { useProfilesStore, useSubscribesStore } from '@/stores'
import {
  generateConfig,
  restoreProfile,
  applyProfilePreset,
  getManagedToggleStates,
  setManagedToggle,
  ensureNodeGroupOutlet,
  removeNodeGroupReferences,
} from '@/utils'
import { lostConfigPaths, detachedMembers } from '@/utils/profileEditWarnings'
import {
  dnsReferences,
  outboundReferences,
  profileIssues,
  renameNativeDetours,
} from '@/utils/profileReferences'

const m = vi.hoisted(() => ({
  disk: new Map<string, string>(),
}))

vi.mock('@/bridge', () => ({
  FileExists: async (path: string) => m.disk.has(path),
  ReadFile: async (path: string) => m.disk.get(path),
  WriteFile: async (path: string, text: string) => m.disk.set(path, text),
  EventsOn: () => () => {},
}))
vi.mock('@/lang', () => ({
  default: {
    global: { t: (key: string) => key, locale: { value: 'en' }, availableLocales: ['en'] },
  },
  loadLocale: vi.fn(),
}))

beforeEach(() => {
  m.disk.clear()
  setActivePinia(createPinia())
})

const gen = async (profile: App.Profile) =>
  JSON.parse(
    JSON.stringify(
      await generateConfig(profile, {
        enablePluginProcessing: false,
        enableScriptProcessing: false,
        enableStableConfigCompat: false,
        enableMixinProcessing: false,
      }),
    ),
  )
const plain = () =>
  restoreProfile(
    {
      inbounds: [{ type: 'mixed', tag: 'mix', listen: '127.0.0.1', listen_port: 13001 }],
      outbounds: [{ type: 'direct', tag: 'local' }],
      dns: { servers: [{ type: 'local', tag: 'system' }], final: 'system', rules: [] },
      route: { rules: [], final: 'local', rule_set: [], default_domain_resolver: 'system' },
    },
    'Test',
  )
const node = (port: number) =>
  JSON.stringify([{ type: 'socks', tag: 'N', server: '127.0.0.1', server_port: port }])

it('a DNS-only edit keeps tracking the active subscription', async () => {
  const profile = plain()
  const sub = useSubscribesStore().getSubscribeTemplate('S', { url: 'https://example.invalid' })
  sub.proxies = [{ tag: 'N', type: 'socks', id: 'n' }]
  useSubscribesStore().subscribes = [sub]
  m.disk.set(sub.path, node(1080))
  profile.outbounds = [
    {
      ...DefaultOutbound(),
      tag: 'Proxy',
      id: 's',
      outbounds: [{ id: sub.id, type: 'Subscription', tag: 'S' }],
    },
  ]
  profile.route.final = 's'
  const baseline = await gen(profile)
  const edited = structuredClone(baseline)
  edited.dns.servers.push({ type: 'udp', tag: 'extra', server: '127.0.0.1', server_port: 5300 })
  const restored = restoreProfile(edited, 'Edited', {
    profile,
    baseline,
    subscriptionIds: [sub.id],
  })
  m.disk.set(sub.path, node(1081))
  const originalAfterUpdate = await gen(profile)
  const newAfterUpdate = await gen(restored)
  expect(originalAfterUpdate.outbounds.find((o: Recordable) => o.tag === 'N').server_port).toBe(
    1081,
  )
  expect(newAfterUpdate.outbounds.find((o: Recordable) => o.tag === 'N').server_port).toBe(1081)
})

it('retains a valid TCP keepalive option in the source editor', async () => {
  const profile = plain()
  const baseline = await gen(profile)
  const edited = structuredClone(baseline)
  edited.inbounds[0].tcp_keep_alive = '20s'
  const regenerated = await gen(restoreProfile(edited, 'Edited', { profile, baseline }))
  expect(regenerated.inbounds[0].tcp_keep_alive).toEqual('20s')
})

it('retains a disabled GUI rule when editing only an active rule in JSON', async () => {
  const profile = plain()
  profile.route.rules = [
    { ...DefaultRouteRule(), type: RuleType.Domain, payload: 'active.invalid', outbound: 'local' },
    {
      ...DefaultRouteRule(),
      enable: false,
      type: RuleType.Domain,
      payload: 'disabled.invalid',
      outbound: 'local',
    },
  ]
  const baseline = await gen(profile)
  const edited = structuredClone(baseline)
  edited.route.rules[0].domain = 'new.invalid'
  const restored = restoreProfile(edited, 'Edited', { profile, baseline })
  expect(restored.route.rules.map((rule) => rule.payload)).toContain('disabled.invalid')
})

it('does not confuse the generated internal ID with a native tag', async () => {
  const profile = plain()
  const baseline = await gen(profile)
  const edited = structuredClone(baseline)
  edited.outbounds = [
    { type: 'selector', tag: 'Select', outbounds: ['local', 'out-0'] },
    { type: 'direct', tag: 'local' },
    { type: 'socks', tag: 'out-0', server: '127.0.0.1', server_port: 1080 },
  ]
  edited.route.final = 'out-0'
  const restored = restoreProfile(edited, 'Edited', { profile, baseline })
  expect((await gen(restored)).route.final).toBe('out-0')
})

it('adding a different inbound at index 0 does not reroute existing rules', async () => {
  const profile = plain()
  profile.route.rules = [
    {
      ...DefaultRouteRule(),
      type: RuleType.Inbound,
      payload: profile.inbounds[0]!.id,
      outbound: 'local',
    },
  ]
  const baseline = await gen(profile)
  const edited = structuredClone(baseline)
  edited.inbounds.unshift({ type: 'socks', tag: 'new', listen: '127.0.0.1', listen_port: 13002 })
  const restored = restoreProfile(edited, 'Edited', { profile, baseline })
  expect((await gen(restored)).route.rules[0].inbound).toBe('mix')
})

it('keeps explicit proxy-list overrides on remote DNS even if unmatched traffic uses local DNS', async () => {
  const profile = useProfilesStore().getProfileTemplate('Test', 'proxy-list')
  profile.route.quick_rules = { proxy: ['proxy.invalid'], direct: ['local.invalid'], block: [] }
  const doc = await gen(profile)
  expect(doc.dns.final).toBe('Local-DNS')
  expect(doc.dns.rules.find((r: Recordable) => r.domain_suffix === 'proxy.invalid').server).toBe(
    'Remote-DNS',
  )
})

it('changing a routing preset preserves a custom reject rule matching GeoSite-CN', () => {
  const profile = useProfilesStore().getProfileTemplate('Test')
  const custom = {
    ...DefaultRouteRule(),
    id: 'custom-reject',
    payload: 'GeoSite-CN',
    action: 'reject' as const,
    outbound: 'drop',
  }
  profile.route.rules.unshift(custom)
  applyProfilePreset(profile, 'global')
  expect(profile.route.rules.some((rule) => rule.id === custom.id)).toBe(true)
})

it('an ICMP proxy rule is not treated as a system direct rule', () => {
  const profile = useProfilesStore().getProfileTemplate('Test')
  const rule = profile.route.rules.find((rule) => rule.payload === 'icmp')!
  rule.outbound = profile.primary_proxy_outbound!
  const previous = getManagedToggleStates(profile)
  setManagedToggle(profile, 'directIcmp', false)
  expect([previous.directIcmp, rule.enable]).toEqual([false, true])
})

it('cascade removal cannot leave references to a deleted outlet', () => {
  const profile = useProfilesStore().getProfileTemplate('Test')
  const generated = ensureNodeGroupOutlet(
    profile.outbounds,
    { id: 'G', name: 'group' },
    'manual',
    'M',
  )
  profile.dns.servers[0]!.detour = generated.id
  profile.experimental.clash_api.external_ui_download_detour = generated.id
  profile.route.rule_set[0]!.download_detour = generated.id
  profile.primary_proxy_outbound = generated.id
  removeNodeGroupReferences('G', [profile])
  expect(profile.outbounds.map((o) => o.id)).not.toContain(generated.id)
  expect([
    profile.dns.servers[0]!.detour,
    profile.experimental.clash_api.external_ui_download_detour,
    profile.route.rule_set[0]!.download_detour,
    profile.primary_proxy_outbound,
  ]).not.toContain(generated.id)
})

it('keeps protocol extensions on a same-type edit, excludes them on UDP and restores them on HTTPS', async () => {
  const input = await gen(plain())
  const tls = { server_name: 'resolver.invalid', alpn: ['h2'] }
  input.dns.servers.push({ type: 'https', tag: 'extra', server: '127.0.0.1', tls })
  const profile = restoreProfile(input)
  const server = profile.dns.servers.find((s) => s.tag === 'extra')!
  const generated = async () =>
    (await gen(profile)).dns.servers.find((s: Recordable) => s.tag === 'extra')
  server.server = '192.0.2.1'
  expect(await generated()).toMatchObject({ server: server.server, tls })
  server.type = DnsServer.Udp
  expect(await generated()).toEqual({ type: 'udp', tag: 'extra', server: server.server })
  server.type = DnsServer.Https
  expect(await generated()).toMatchObject({ server: server.server, tls })
})

it('checks duplicate tags each time disabled inbounds become active', async () => {
  const p = plain()
  p.inbounds.push({ ...p.inbounds[0]!, id: 'second', enable: false })
  expect(profileIssues(p)).toEqual([])
  p.inbounds[1]!.enable = true
  await expect(gen(p)).rejects.toThrow('duplicateTag mix')
  p.inbounds[1]!.tag = 'another'
  p.dns.servers.push({ ...p.dns.servers[0]!, id: 'second' })
  await expect(gen(p)).rejects.toThrow('duplicateTag system')
})

it('checks DNS bootstrap, default, route resolve, business binding and native outbound references', async () => {
  const doc = await gen(plain())
  doc.dns.servers.push({
    type: 'tls',
    tag: 'tls',
    server: 'resolver.invalid',
    domain_resolver: { server: 'system', strategy: 'ipv4_only' },
  })
  doc.outbounds[0].domain_resolver = 'system'
  doc.route.rules.push({ domain: 'example.invalid', action: 'resolve', server: 'system' })
  doc.dns.rules.push({ domain: 'example.invalid', server: 'system' })
  const p = restoreProfile(doc)
  const bootstrap = p.dns.servers.find((s) => s.tag === 'system')!
  p.route.rules.push({
    ...DefaultRouteRule(),
    outbound: 'local',
    service_dns_server_id: bootstrap.id,
  })
  expect(
    dnsReferences(p)
      .filter((r) => r.id === bootstrap.id)
      .map((r) => r.path),
  ).toEqual(
    expect.arrayContaining([
      'dns[tls].domain_resolver',
      'route.default_domain_resolver',
      'dns.final',
      'dns.rules[0].server',
      'outbounds[local].domain_resolver',
      'route.rules[0].server',
      'route.rules[1].service_dns_server_id',
    ]),
  )
  p.dns.servers = p.dns.servers.filter((s) => s.id !== bootstrap.id)
  await expect(gen(p)).rejects.toThrow('missingReference')
})

it('accepts a native final target and rejects a missing DNS detour before generation', async () => {
  const p = plain()
  expect(p.route.final).toBe('local')
  expect(profileIssues(p)).toEqual([])
  p.dns.servers[0]!.detour = 'deleted'
  expect(outboundReferences(p).find((ref) => ref.path === 'dns[system].detour')?.id).toBe('deleted')
  await expect(gen(p)).rejects.toThrow('dns[system].detour')
})

it('warns when dynamic membership is dropped and reports changed paths without their values', () => {
  const original = plain()
  original.outbounds.push({
    ...DefaultOutbound(),
    tag: 'Proxy',
    outbounds: [{ tag: 'A', type: 'Subscription', id: 'a' }],
  })
  const draft = structuredClone(original)
  draft.outbounds[0]!.outbounds = [{ tag: 'node', type: 'Native', id: 'node' }]
  expect(detachedMembers(original, draft)).toEqual(['Proxy / A'])
  expect(
    lostConfigPaths(
      { outbounds: [{ tag: 'a', password: 'private', tls: { enabled: true } }] },
      { outbounds: [{ tag: 'b' }, { tag: 'a', tls: { enabled: true } }] },
    ),
  ).toEqual(['outbounds[0].password'])
})

it('does not classify a rule as managed once its action or binding changes', () => {
  const p = useProfilesStore().getProfileTemplate('Edited')
  setManagedToggle(p, 'directIcmp', true)
  const icmp = p.route.rules.find(
    (rule) => rule.payload === 'icmp' && rule.action === RuleAction.Route,
  )!
  icmp.service_dns_server_id = p.dns.servers[0]!.id
  setManagedToggle(p, 'directIcmp', false)
  expect(icmp.enable).toBe(true)
})

it('tracks native detours when a strategy is renamed or removed by a group cascade', () => {
  const p = plain()
  const strategy = ensureNodeGroupOutlet(p.outbounds, { id: 'G', name: 'group' }, 'manual', 'M')
  const native = p.native!.outbounds![0]!
  native.detour = strategy.tag
  expect(outboundReferences(p)).toContainEqual(
    expect.objectContaining({
      id: strategy.id,
      path: 'native[local].detour',
    }),
  )
  renameNativeDetours(p, strategy.tag, 'New')
  strategy.tag = 'New'
  expect(native.detour).toBe('New')
  removeNodeGroupReferences('G', [p])
  expect(native).not.toHaveProperty('detour')
})

it('rejects a concurrent merge where a new rule references a newly removed strategy', async () => {
  const store = useProfilesStore()
  const opened = plain()
  opened.outbounds.push({ ...DefaultOutbound(), id: 'group', tag: 'Proxy' })
  const draft = structuredClone(opened)
  draft.route.rules.push({
    ...DefaultRouteRule(),
    type: RuleType.Domain,
    payload: 'example.invalid',
    outbound: 'group',
  })
  expect(profileIssues(draft)).toEqual([])
  const current = structuredClone(opened)
  current.outbounds = []
  store.profiles.push(current)
  await expect(store.editProfile(opened.id, draft, opened)).rejects.toThrow('another session')
  expect(store.profiles[0]!.route.rules).toEqual(current.route.rules)
  expect(m.disk.size).toBe(0)
})

it('rejects duplicate IDs even when the display tags differ', async () => {
  const p = plain()
  p.dns.servers.push({ ...p.dns.servers[0]!, tag: 'second' })
  await expect(gen(p)).rejects.toThrow('ambiguousReference')
})
