import { it, expect } from 'vitest'

import { diffSubscription, changedSubscriptionIds } from '../subscriptionDiff'
const nodes = (...ids: string[]) => ids.map((id) => ({ id, tag: id, type: 'ss' }))
it('compares stable ids and nested parameters without exposing credentials', () => {
  const diff = diffSubscription(
    nodes('a', 'b', 'c'),
    [{ password: 'hidden', nested: { tag: 'A' } }, { a: 2, b: 1 }, {}],
    nodes('b', 'a', 'd').map((n) => ({ ...n, tag: n.id + '2' })),
    [{ tag: 'b2', b: 1, a: 2 }, { password: 'hidden', nested: { tag: 'B' } }, {}],
    null,
    {},
    'old',
    'next',
  )
  expect(diff).toEqual({
    version: 'next',
    added: ['d'],
    removed: ['c'],
    changed: ['a'],
    renamed: ['b'],
    alsoRenamed: ['a'],
    dns: true,
    reordered: true,
  })
  expect(JSON.stringify(diff)).not.toContain('hidden')
})
it('review: first identical refresh of a legacy subscription should not request restart', () => {
  const proxies = nodes('one')
  const cache = [{ tag: 'one' }]
  const lastDiff = diffSubscription(
    proxies,
    cache,
    proxies,
    cache,
    undefined,
    undefined,
    undefined,
    'initial',
  )
  const previous = { id: 's', proxies, updateTime: 100 } as App.Subscription
  expect(changedSubscriptionIds([previous], [{ ...previous, lastDiff, updateTime: 200 }])).toEqual(
    [],
  )
})

it('keeps the revision and suppresses events for identical refreshes', () => {
  const proxies = nodes('one')
  const lastDiff = diffSubscription(
    proxies,
    [{ tag: 'one' }],
    proxies,
    [{ __id__: 'runtime' }],
    null,
    undefined,
    'old',
    'next',
  )
  const item = { id: 'sub', lastDiff, proxies } as App.Subscription
  expect(lastDiff.version).toEqual('old')
  expect(changedSubscriptionIds([item], [{ ...item, updateTime: 300, upload: 200 }])).toEqual([])
  expect(changedSubscriptionIds([item], [])).toEqual(['sub'])
})
