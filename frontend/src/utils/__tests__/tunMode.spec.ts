import { spawnSync } from 'node:child_process'
import { mkdtempSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { delimiter, join } from 'node:path'
import { createPinia, setActivePinia } from 'pinia'
import { it, expect, vi, beforeEach } from 'vitest'

import { DefaultInboundTun, DefaultRouteRule } from '@/constant/profile'
import { RuleAction, RuleType } from '@/enums/kernel'
import { explainCoreConfigCheckError } from '@/utils/coreConfigValidation'
import { generateInbounds, setTunDNSMode, tunDNSMode } from '@/utils/inbounds'
import { activeDnsHijacks } from '@/utils/managedRules'
import { migrateProfiles } from '@/utils/migration'
import { restoreProfile } from '@/utils/restorer'
import { editInboundReference } from '@/utils/rulesetReferences'

vi.mock('@/bridge', () => ({ ReadFile: vi.fn(), WriteFile: vi.fn(), EventsOn: () => () => {} }))
vi.mock('@/lang', () => ({
  default: { global: { t: (k: string) => k, locale: { value: 'en' }, availableLocales: ['en'] } },
  loadLocale: vi.fn(),
}))
beforeEach(() => {
  setActivePinia(createPinia())
})
const base = () => ({
  inbounds: [{ type: 'tun', tag: 'tun0', ...DefaultInboundTun(), auto_route: false }],
  outbounds: [{ type: 'direct', tag: 'local' }],
  route: { rules: [{ action: 'hijack-dns', protocol: 'dns' }], final: 'local' },
})
it('preserves unknown modes, clears legacy values and does not touch independent hijacks', async () => {
  const p = restoreProfile(base(), 'Test')
  const inbound = p.inbounds[0]!
  expect(generateInbounds([inbound])[0]).not.toHaveProperty('dns_mode')
  inbound.native = { dns_mode: 'native', other: true }
  const saved = vi.fn().mockResolvedValue('')
  await migrateProfiles([p], saved)
  expect(inbound.tun!.dns_mode).toBe('native')
  expect(saved).toHaveBeenCalledOnce()
  expect(inbound.native).toEqual({ other: true })
  inbound.native.dns_mode = 'disabled'
  const before = structuredClone(p.route)
  setTunDNSMode(inbound, '')
  expect(generateInbounds([inbound])[0]).not.toHaveProperty('dns_mode')
  expect(p.route).toEqual(before)
  expect(activeDnsHijacks(p.route.rules)).toHaveLength(1)
  p.route.rules[0]!.enable = false
  expect(activeDnsHijacks(p.route.rules)).toEqual([])
  const raw = base()
  const unknown = restoreProfile(
    {
      ...raw,
      inbounds: [
        { ...raw.inbounds[0], dns_mode: 'future' },
        { type: 'http', tag: 'second' },
      ],
    },
    'Test',
  )
  setTunDNSMode(unknown.inbounds[0]!, 'disabled')
  setTunDNSMode(unknown.inbounds[1]!, 'hijack')
  expect(tunDNSMode(unknown.inbounds[0]!)).toBe('future')
  expect(generateInbounds(unknown.inbounds)[0]).toMatchObject({ dns_mode: 'future' })
  expect(generateInbounds(unknown.inbounds)[1]).not.toHaveProperty('dns_mode')
  expect(String(explainCoreConfigCheckError('json: unknown field "dns_mode"', {}))).toMatch(
    /default/,
  )
})

it('checks each generated TUN DNS mode without starting or changing the host network', () => {
  const dir = mkdtempSync(join(tmpdir(), 'gsb-tun-'))
  try {
    const p = restoreProfile(base(), 'Test')
    for (const mode of ['native', 'disabled', 'hijack', '']) {
      const inbound = p.inbounds[0]!
      setTunDNSMode(inbound, mode)
      const inbounds = generateInbounds([inbound])
      expect(tunDNSMode(restoreProfile({ inbounds }, 'Test').inbounds[0]!)).toBe(mode || undefined)
      writeFileSync(
        join(dir, 'test.json'),
        JSON.stringify({ inbounds, outbounds: [{ type: 'direct', tag: 'local' }] }),
      )
      for (const bin of (process.env.SING_BOX_TEST_BINARIES || '')
        .split(delimiter)
        .filter(Boolean)) {
        const check = spawnSync(bin, ['check', '--disable-color', '-c', 'test.json', '-D', dir], {
          cwd: dir,
          timeout: 4000,
          encoding: 'utf8',
        })
        expect(check.status, check.stderr + check.stdout).toBe(0)
      }
    }
  } finally {
    rmSync(dir, { recursive: true, force: true })
  }
})
it('updates nested inbound labels atomically and protects disabled and unparseable references', () => {
  const p = restoreProfile(base(), 'Test')
  const inbound = p.inbounds[0]!
  const inline: App.Rule = {
    ...DefaultRouteRule(),
    type: RuleType.Inline,
    action: RuleAction.Route,
    enable: false,
    payload: '{"rules":[{"inbound":["tun0"],"domain":"tun0"}]}',
  }
  p.route.rules.push(inline)
  editInboundReference(p, inbound.id, 'office')
  expect(inline.payload).toBe('{"rules":[{"inbound":["office"],"domain":"tun0"}]}')
  expect(() => editInboundReference(p, inbound.id)).toThrow()
  inline.payload = '{'
  expect(() => editInboundReference(p, inbound.id, 'another')).toThrow()
  expect(inbound.tag).toBe('office')
})
