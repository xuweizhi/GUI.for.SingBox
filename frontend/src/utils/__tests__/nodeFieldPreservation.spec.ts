import { expect, it } from 'vitest'

import {
  buildSingBoxOutbound,
  outboundToCustomNodeDraft,
  parseCustomNodeUri,
} from '@/utils/customNode'
import { shareNode, utf8Base64 } from '@/utils/nodeShare'
import {
  renameSubscriptionReferences,
  validateSubscriptionChanges,
} from '@/utils/subscriptionConfig'

it('retains fields outside the editor when only the port changes', () => {
  const before = {
    type: 'socks',
    tag: 'Example',
    server: '127.0.0.1',
    server_port: 1030,
    version: '5',
    connect_timeout: '9s',
    tcp_fast_open: true,
  }
  const draft = outboundToCustomNodeDraft(before)!
  draft.server_port = 1031
  expect(buildSingBoxOutbound(draft)).toEqual({
    ok: true,
    outbound: { ...before, server_port: 1031 },
  })
})
it('does not enable skipCertVerify for the text value "false"', () => {
  const value = {
    ps: 'Test',
    add: 'example.invalid',
    port: '443',
    tls: 'tls',
    id: '00000000-0000-4000-8000-000000000001',
    skipCertVerify: 'false',
  }
  const result = parseCustomNodeUri('vmess://' + utf8Base64(JSON.stringify(value)))
  expect(result).toMatchObject({ ok: true, draft: { insecure: false } })
})
it('preserves encoded literals in WebSocket paths through a share link', () => {
  const node = {
    type: 'trojan',
    tag: 'Demo',
    server: 'example.invalid',
    server_port: 443,
    password: 'demo',
    transport: { type: 'ws', path: '/test%2Fsub' },
  }
  const u = new URL('trojan://demo@example.invalid:443?type=ws&security=none#Demo')
  u.searchParams.set('path', node.transport.path)
  expect
    .soft(parseCustomNodeUri(u.href))
    .toMatchObject({ ok: true, draft: { transportPath: node.transport.path } })
  expect(shareNode(node)).toHaveProperty('uri')
})

it('merges nested transport changes, removes cleared fields and keeps unmodeled TLS options', () => {
  const node = {
    type: 'trojan',
    tag: 'Demo',
    server: 'example.invalid',
    server_port: 443,
    password: 'sample',
    tls: { enabled: true, server_name: 'initial', alpn: ['h2', 'http/1.1'] },
    transport: { type: 'ws', path: '/old', headers: { Host: 'initial', 'X-Custom': 'keep' } },
  }
  const draft = outboundToCustomNodeDraft(node)!
  draft.sni = ''
  draft.transportPath = '/new'
  draft.transportHost = ''
  expect(buildSingBoxOutbound(draft)).toEqual({
    ok: true,
    outbound: {
      ...node,
      tls: { enabled: true, alpn: node.tls.alpn },
      transport: { type: 'ws', path: '/new', headers: { 'X-Custom': 'keep' } },
    },
  })
  expect(node.transport.headers.Host).toBe('initial')
  draft.transportType = 'grpc'
  draft.grpcServiceName = 'new-service'
  expect(buildSingBoxOutbound(draft)).toMatchObject({
    outbound: { transport: { type: 'grpc', service_name: 'new-service' } },
  })
})

it('refuses duplicate final tags and checks edited node references without blocking external detours', () => {
  const before = [{ tag: 'A' }]
  const after = [
    { tag: 'B', detour: 'A' },
    { tag: 'Selector', default: 'A', outbounds: ['A', 'B'] },
  ]
  const dns = { resolver: 'd', servers: [{ tag: 'd', detour: 'A', endpoint: 'A' }] }
  expect(() => validateSubscriptionChanges(before, [...before, ...before])).toThrow('Duplicate')
  expect(() => validateSubscriptionChanges(before, after, dns)).toThrow('removed node')
  expect(() => validateSubscriptionChanges(before, [{ tag: 'B', detour: 'profile' }], dns)).toThrow(
    'removed node',
  )
  renameSubscriptionReferences(after, dns.servers, new Map([['A', 'new']]))
  expect(after).toEqual([
    { tag: 'B', detour: 'new' },
    { tag: 'Selector', default: 'new', outbounds: ['new', 'B'] },
  ])
  expect(dns.servers[0]).toMatchObject({ endpoint: 'new', detour: 'new' })
  expect(() =>
    validateSubscriptionChanges(before, [...after, { tag: 'new', detour: 'profile' }], dns),
  ).not.toThrow()
})
