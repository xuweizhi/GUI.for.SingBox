import { afterEach, expect, it, vi } from 'vitest'

import { ApplyCoreCandidate, ExecBackground } from '@/bridge/browser/go/bridge/App'

import {
  makeNodeCatalog,
  profileNodeKey,
  selectorIdentities,
  subscriptionNodeKey,
} from '@/utils/nodePreferences'
import { indexSelectors, transferCatalog } from '@/utils/selectorCatalog'

vi.mock('@/stores', () => ({ useWebuiAuthStore: () => ({ sessionRevision: 0 }) }))
afterEach(() => vi.unstubAllGlobals())

it('keeps large selection catalogs compact across generation, apply and staged start', async () => {
  const profile = 'ID_profile0'
  const keys = new Map<string, string>()
  const id = (i: number) => 'ID_' + String(i).padStart(8, '0')
  const nodes = Array.from({ length: 2000 }, (_, i) => {
    const tag = 'node-' + i
    keys.set(tag, subscriptionNodeKey(id(0), id(i)))
    return { type: 'socks', tag, server: '127.0.0.1', server_port: 1000 + i }
  })
  const tags = nodes.map((n) => n.tag)
  const groups = Array.from({ length: 80 }, (_, i) => {
    const tag = 'g' + i
    keys.set(tag, profileNodeKey(profile, 'outbound', id(i)))
    return { type: 'selector', tag, outbounds: i % 2 ? [...tags].reverse() : tags }
  })
  const config = { outbounds: [...nodes, ...groups] }
  const selectors = selectorIdentities(config, keys, new Map())
  const base = makeNodeCatalog(JSON.stringify(config, null, 2), profile, keys)
  const compact = { ...base, ...indexSelectors(selectors) }
  expect(compact.selectorMembers).toHaveLength(nodes.length)
  expect(
    compact.selectors.every((group, i) =>
      group.memberIds.every((n, j) => compact.selectorMembers[n - 1] === selectors[i]!.members[j]),
    ),
  ).toBe(true)
  expect(transferCatalog(compact)).toBe(compact)
  const legacy = { ...base, selectionVersion: 1, selectors }
  let body = ''
  vi.stubGlobal('fetch', async (_url: string, init: RequestInit) => {
    body = String(init.body)
    return { status: 200, ok: true, text: async () => '{}' }
  })
  await ApplyCoreCandidate(
    { pid: 1, started: 1, active: 'cfg', sources: 'src', runtime: 'rt' },
    '1-2-3-4',
    profile,
    legacy,
    false,
    {},
    { subscription: true },
  )
  expect(Buffer.byteLength(body)).toBeLessThan(1_100_000)
  expect(JSON.parse(body).args[0].catalog).toEqual(compact)
  await ExecBackground('core', [], '', '', { Candidate: { catalog: legacy } })
  expect(Buffer.byteLength(body)).toBeLessThan(1_100_000)
  expect(JSON.parse(body).args[4].Candidate.catalog).toEqual(compact)
})

it('preserves upstream chains and rejects contradictory identities instead of merging by key alone', () => {
  const node = { tag: 'n', kind: 'socks', key: 'source', chain: ['via'] }
  const group = { tag: 'g', kind: 'selector', key: 'group', chain: [], members: [node] }
  const second = {
    ...group,
    tag: 'g2',
    members: [structuredClone(node), { ...node, tag: 'alias' }],
  }
  const compact = indexSelectors([group, second])
  expect(compact.selectorMembers).toHaveLength(2)
  expect(compact.selectors[1]?.memberIds).toEqual([1, 2])
  second.members[0]!.chain = ['different']
  expect(() => indexSelectors([group, second])).toThrow(/Conflicting/)
  expect(() =>
    transferCatalog({ selectionVersion: 1, selectors: [group], selectorMembers: [] }),
  ).toThrow(/Mixed/)
})
