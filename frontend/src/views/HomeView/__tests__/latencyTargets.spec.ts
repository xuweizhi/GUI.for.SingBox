import { describe, it, expect, vi } from 'vitest'
import { effectScope, ref, nextTick } from 'vue'

import type { CoreApiProxy } from '@/types/kernel'

import { latencyTargets } from '../latencyTargets'
import { summarizeHealth, assessNode, useSavedSearches } from '../nodeHealth'
const names = Array.from({ length: 1000 }, (_, i) => 'n' + i)
const proxies = Object.fromEntries(
  names.map((name) => [name, { name, type: 'Trojan', history: [] }]),
) as unknown as Record<string, CoreApiProxy>
describe('latency scopes', () => {
  it('takes an immutable subset, removes duplicates, stale members and busy nodes', () => {
    const visible = names.slice(0, 8)
    const select = (mode: 'visible' | 'failed') =>
      latencyTargets(
        mode,
        names,
        [...visible, 'n1', 'missing'],
        proxies,
        new Set(['n0']),
        (n) => n === 'n2',
      ).names
    const batch = select('visible')
    expect(select('failed')).toEqual(['n2'])
    visible.splice(0, 8)
    expect(batch).toEqual(names.slice(1, 8))
    expect(select('failed')).toHaveLength(0)
  })
  it('keeps failed samples over stale successes and expires by time and chain', () => {
    const proxy = { ...proxies.n1!, history: [{ delay: 2, time: new Date(500).toISOString() }] }
    const sample = { delay: 0, at: 1000 }
    expect(assessNode(proxy, sample, 1001).status).toBe('failed')
    expect(assessNode(proxy, sample, 901000).status).toBe('expired')
    expect(assessNode(proxy, sample, 4000, 2000).status).toBe('expired')
    expect(assessNode({ ...proxy, history: [{ delay: 8 }] }, undefined, 1000).status).toBe(
      'untested',
    )
  })
  it('counts only direct leaf members, preserves ties and ranks visible successes', () => {
    const health = summarizeHealth(
      [...names.slice(0, 6), 'policy', 'n1'],
      ['n2', 'n1', 'n4', 'n3'],
      { ...proxies, policy: { ...proxies.n0!, type: 'Selector' } },
      new Set(['n5']),
      () => ({ status: 'success', at: 10, delay: 12 }),
    )
    expect(health).toMatchObject({ success: 5, busy: 1, total: 6 })
    expect(health.recommended.map((v) => v.name)).toEqual(['n1', 'n2', 'n3'])
  })
  it('isolates explicit searches per profile and limits storage', async () => {
    const cache = new Map()
    vi.stubGlobal('localStorage', {
      getItem: (k: string) => cache.get(k),
      setItem: (k: string, v: string) => cache.set(k, v),
    })
    const scope = effectScope()
    try {
      const profile = ref('a')
      const { saved, change } = scope.run(() => useSavedSearches(() => profile.value))!
      names.slice(0, 12).forEach((n) => change(n))
      change(' n11 ')
      expect(saved.value).toHaveLength(10)
      profile.value = 'b'
      await nextTick()
      expect(saved.value).toEqual([])
      profile.value = 'a'
      await nextTick()
      change('n11', true)
      expect(saved.value).not.toContain('n11')
    } finally {
      scope.stop()
      vi.unstubAllGlobals()
    }
  })
})
