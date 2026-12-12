import { describe, expect, it } from 'vitest'

import { parseCustomNodeUri } from '@/utils/customNode'
import { shareNode, utf8Base64 } from '@/utils/nodeShare'

const base = { server: '2001:db8::1', server_port: 80, tag: '香港 + #1' }
const tls = { enabled: true, server_name: 'example.net', insecure: false }
describe('verified share links', () => {
  it('encodes a SIP002 fixture including an IPv6 literal and UTF-8', () => {
    const out = shareNode({
      ...base,
      type: 'shadowsocks',
      method: 'aes-256-gcm',
      password: 'pass:word',
    })
    expect(out).toEqual({
      uri: 'ss://YWVzLTI1Ni1nY206cGFzczp3b3Jk@[2001:db8::1]:80#%E9%A6%99%E6%B8%AF%20%2B%20%231',
    })
    expect(utf8Base64('香港')).toBe('6aaZ5riv')
  })
  it.each([
    { type: 'shadowsocks', method: 'chacha20-ietf-poly1305', password: '中?+/=#%' },
    {
      type: 'trojan',
      password: 'a@:#/%?',
      tls,
      transport: { type: 'ws', path: '/a?b=中', headers: { Host: 'a.net' } },
    },
    {
      type: 'vmess',
      uuid: '94caca4d-166a-4771-a72a-c0dbb59a9e40',
      tls,
      transport: { type: 'http', host: ['a.net'] },
    },
    {
      type: 'vless',
      uuid: '94caca4d-166a-4771-a72a-c0dbb59a9e40',
      tls: { ...tls, reality: { enabled: true, public_key: 'a+b=', short_id: '12' } },
      transport: { type: 'grpc', service_name: 'grpc' },
    },
    { type: 'hysteria2', password: 'p:#/中', tls, obfs: { type: 'salamander', password: '?+/' } },
  ])('roundtrips $type', (n) => {
    const link = shareNode({ ...base, ...n, __id__: '1' })
    expect(link).toHaveProperty('uri')
    if ('uri' in link)
      expect(parseCustomNodeUri(link.uri)).toMatchObject({
        ok: true,
        draft: { tag: base.tag, server: base.server, server_port: 80 },
      })
  })
  it('refuses lossy fields or external dependencies', () => {
    const n = { ...base, type: 'trojan', password: 'secret', tls }
    for (const extra of [
      { tls: { ...tls, alpn: ['h2'] } },
      { detour: 'other' },
      { domain_resolver: 'dns' },
      { _gui_kind: 'endpoint' },
      { foo: false },
      { server_port: 0 },
      { password: '' },
      { type: 'socks' },
    ]) {
      const result = shareNode({ ...n, ...extra })
      expect(result).toHaveProperty('reason')
      expect(JSON.stringify(result)).not.toContain('secret')
    }
    expect(shareNode(n, true)).toEqual({ reason: 'requires_dependencies' })
  })
})
