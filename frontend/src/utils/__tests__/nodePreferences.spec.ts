import { describe, expect, it } from 'vitest'

import {
  legacyNodeKeys,
  makeNodeCatalog,
  profileFingerprint,
  readNodeCatalog,
  rememberNode,
  subscriptionNodeKey,
} from '../nodePreferences'

describe('runtime node catalog', () => {
  it('does not reintroduce a pending change for a renamed profile or an equivalent YAML mixin', () => {
    const profile = {
      name: 'before',
      mixin: { format: 'json', config: '{"dns":{"rules":["a","b"]}}', priority: 'mixin' },
    } as App.Profile
    const installed = profileFingerprint(profile)
    profile.name = 'after'
    profile.mixin.format = 'yaml'
    profile.mixin.config = 'dns: {rules: [a, b]}'
    expect(profileFingerprint(profile)).toBe(installed)
    profile.mixin.config = 'dns: {rules: [b, a]}'
    expect(profileFingerprint(profile)).not.toBe(installed)
    profile.mixin.config = 'invalid: ['
    expect(profileFingerprint(profile)).not.toBe(installed)
  })

  it('rejects stale or malformed catalogs on reconnect, including a missing legacy file', () => {
    const keys = new Map([['__proto__', subscriptionNodeKey('a', '1')]])
    const catalog = makeNodeCatalog('running config', 'profile', keys)
    const serialized = JSON.stringify(catalog)
    expect(readNodeCatalog('running config', serialized)).toEqual(catalog)
    expect(readNodeCatalog('changed config', serialized)).toBeUndefined()
    expect(readNodeCatalog('running config', '')).toBeUndefined()
    expect(
      readNodeCatalog('running config', JSON.stringify({ ...catalog, nodes: [true] })),
    ).toBeUndefined()
  })

  it('avoids attributing ambiguous tags on older cores and bounds the recent list', () => {
    const subscriptions = ['a', 'b'].map((id) => ({
      id,
      name: id.toUpperCase(),
      proxies: [{ tag: 'same', id: '1' }],
    })) as App.Subscription[]
    const keys = legacyNodeKeys(undefined, subscriptions)
    expect(keys.get('same')).toBeUndefined()
    expect(keys.get('same [B]')).toBe(subscriptionNodeKey('b', '1'))
    expect(
      rememberNode(
        Array.from({ length: 30 }, (_, i) => String(i)),
        'new',
      ),
    ).toHaveLength(30)
  })
})
