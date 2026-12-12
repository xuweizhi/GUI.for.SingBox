import { describe, it, expect } from 'vitest'

import { CommonServiceRulesetPresets } from '@/constant/profilePresets'

import { compileServiceDns, isDomainService } from '../serviceDns'

const github = CommonServiceRulesetPresets.find((p) => p.id === 'preset-github')!
const set = {
  id: github.id,
  type: github.type,
  url: github.url,
  tag: github.tag,
  format: github.format,
} as App.ProfileRuleSet
const rule = {
  id: 'r',
  enable: true,
  action: 'route',
  type: 'rule_set',
  payload: set.id,
  service_dns_server_id: 'dns',
  outbound: 'go',
} as App.Rule
const servers = [
  { id: 'dns', tag: 'Renamed' },
  { id: 'alt', tag: 'Local' },
] as App.DnsServerConfig[]
describe('service DNS', () => {
  it('maps by stable ID, removes duplicates and flags later conflicting bindings', () => {
    const result = compileServiceDns(
      [rule, rule, { ...rule, id: 'two', service_dns_server_id: 'alt' }],
      [set],
      servers,
      [],
    )
    expect(result.rules).toEqual([
      { action: 'route', rule_set: [set.tag], server: 'Renamed' },
      { action: 'route', rule_set: [set.tag], server: 'Local' },
    ])
    expect(result.conflicts).toEqual(['two'])
  })
  it('does not derive disabled or blocked rules and rejects dangling or unsupported bindings', () => {
    expect(
      compileServiceDns([{ ...rule, enable: false }, rule], [set], servers, [
        { id: 'go', type: 'block' } as App.Outbound,
      ]).rules,
    ).toEqual([])
    expect(() => compileServiceDns([rule], [set], [], [])).toThrow('not found')
    expect(() => compileServiceDns([{ ...rule, invert: true }], [set], servers, [])).toThrow(
      'Unsupported',
    )
    expect(isDomainService('rule_set', set.id, [{ ...set, url: 'custom' }])).toBe(false)
    expect(isDomainService('port', '443', [])).toBe(false)
    expect(isDomainService('domain_suffix', 'example.org', [])).toBe(true)
  })
})
