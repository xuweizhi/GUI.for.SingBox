import { execFileSync } from 'node:child_process'
import { mkdtempSync, writeFileSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { delimiter, join } from 'node:path'
import { describe, it, expect } from 'vitest'

import {
  coreTailscaleCapability,
  overlaps,
  parseTailscaleDocument,
  tailscaleDraft,
  tailscalePreview,
  writeTailscaleDraft,
} from '../tailscale'
const doc = {
  outbounds: [
    { type: 'socks', tag: 'upstream', server: '127.0.0.1', server_port: 1090 },
    { type: 'selector', tag: 'group', default: 'ts', outbounds: ['ts'] },
  ],
  endpoints: [
    {
      type: 'tailscale',
      tag: 'ts',
      state_directory: 'machines/ts',
      __id_in_gui: 'identity',
      advertise_tags: ['tag:test'],
      udp_timeout: '15s',
    },
  ],
  dns: { servers: [{ type: 'tailscale', tag: 'dns', endpoint: 'ts' }] },
}
describe('Tailscale endpoint wizard', () => {
  it('preserves extra fields and rewrites tag references without mutating the source', () => {
    const input = parseTailscaleDocument(JSON.stringify(doc))
    const draft = tailscaleDraft(input.endpoints[0], 'a')
    const unchanged = tailscalePreview(input, 0, draft)
    expect(unchanged.endpoint).toEqual(doc.endpoints[0])
    expect(unchanged.confirm).toBe(false)
    draft.tag = 'renamed'
    draft.accept_routes = true
    draft.detour = 'upstream'
    const { endpoint, confirm, issues } = tailscalePreview(input, 0, draft)
    expect(issues).toEqual([])
    expect(confirm).toBe(true)
    const saved = JSON.parse(writeTailscaleDraft(input, 0, endpoint))
    expect(saved.endpoints[0]).toEqual({
      ...doc.endpoints[0],
      tag: 'renamed',
      detour: 'upstream',
      accept_routes: true,
    })
    expect(saved.dns.servers[0].endpoint).toEqual('renamed')
    expect(saved.outbounds[1]).toMatchObject({ default: 'renamed', outbounds: ['renamed'] })
    expect(input).toEqual(doc)
  })
  it('protects state and rejects conflicting routes and cycles through selectors', () => {
    const d = tailscaleDraft(undefined, 'id')
    d.state_directory = './machines//ts/'
    d.control_url = 'file:///invalid'
    d.exit_node = 'peer'
    d.advertise_exit_node = true
    d.advertise_routes = '10.0.0.0/8,10.1.0.0/16,::/0,192.0.2.9/24,0.0.0.0/0'
    const errors = tailscalePreview(doc, -1, d).issues.map((i) => i.key)
    expect(errors).toEqual(
      expect.arrayContaining(['duplicateState', 'urlError', 'exitError', 'cidrError', 'overlap']),
    )
    d.detour = 'group'
    expect(tailscalePreview(doc, 0, d).issues.map((i) => i.key)).toContain('detourError')
    expect(overlaps('2001:db8::/32', '2001:0db8:1::/48')).toBe(true)
    expect(overlaps('2001:db8::/32', '2001:db9::/32')).toBe(false)
    expect(overlaps('::/0', '10.0.0.0/8')).toBe(false)
    expect(tailscalePreview(doc, -1, d, ['10.0.0.0/16']).warnings.length).toBeGreaterThan(0)
  })
  it('checks the selected build and distinguishes missing details', () => {
    expect(
      coreTailscaleCapability('sing-box version 1.12.0\nTags: with_tailscale,with_quic').state,
    ).toBe('supported')
    expect(coreTailscaleCapability('sing-box version 1.14.0\nTags: with_clash_api').state).toBe(
      'unsupported',
    )
    expect(coreTailscaleCapability('sing-box version 1.10.0').state).toBe('unsupported')
    expect(coreTailscaleCapability('').state).toBe('unknown')
  })
})
const binaries = (process.env.SING_BOX_TEST_BINARIES ?? '').split(delimiter).filter(Boolean)
describe.skipIf(!binaries.length)('installed Tailscale builds', () => {
  for (const binary of binaries)
    it('checks wizard output in ' + binary, () => {
      const info = coreTailscaleCapability(execFileSync(binary, ['version'], { encoding: 'utf8' }))
      if (info.state !== 'supported') return
      const dir = mkdtempSync(join(tmpdir(), 'gfs-tailscale-'))
      try {
        const draft = {
          ...tailscaleDraft(undefined, 'test'),
          tag: 'ts',
          hostname: 'test-node',
          advertise_routes: '192.168.8.0/24,2001:db8::/48',
          detour: 'upstream',
          control_url: 'https://headscale.invalid',
          accept_routes: true,
        }
        const input = { outbounds: doc.outbounds, endpoints: [] }
        const r = tailscalePreview(input, -1, draft)
        expect(r.issues).toEqual([])
        writeFileSync(join(dir, 'config.json'), writeTailscaleDraft(input, -1, r.endpoint))
        execFileSync(binary, ['check', '-c', join(dir, 'config.json'), '-D', dir], {
          timeout: 10000,
        })
      } finally {
        rmSync(dir, { recursive: true, force: true })
      }
    })
})
