import { describe, expect, it } from 'vitest'

import { regionPresets } from '@/constant/regionPresets'
import { resolveNodeGroup } from '@/utils/nodeGroup'
import { previewRegions, regionDraft } from '@/utils/regionGroups'

const source = (id: string, ...tags: string[]) =>
  ({
    id,
    name: '香港订阅',
    proxies: tags.map((tag, i) => ({ id: String(i), tag, type: 'trojan' })),
  }) as App.Subscription

describe('regional group presets', () => {
  it.each([
    ['HK01', 'HK'],
    ['JP02', 'JP'],
    ['US-01', 'US'],
    ['印度尼西亚 1', 'ID'],
    ['印度尼西亞', 'ID'],
    ['印度', 'IN'],
    ['AUStralia', 'AU'],
    ['U.S. BUS', ''],
    ['UK 1', 'GB'],
    ['🇰🇷', 'KR'],
    ['台灣', 'TW'],
    ['HoNg-KoNg', 'HK'],
    ['Indonesia', 'ID'],
    ['🇭🇰 剩余流量', ''],
    ['到期時間 JP', ''],
  ])('matches node names only for %s', (tag, code) => {
    expect(previewRegions([source('s', tag!)], null, []).rows.map((r) => r.code)).toEqual(
      code ? [code] : [],
    )
  })
  it('resolves all flags and codes, while empty selection never means all', () => {
    const a = source('s', ...regionPresets.flatMap((r) => [r.flag, r.code.toLowerCase() + '03']))
    const result = previewRegions([a], null, [])
    expect(result.rows).toHaveLength(17)
    expect(result.matched).toBe(34)
    expect(result.conflicts).toEqual([])
    expect(previewRegions([a], [], []).rows).toEqual([])
  })
  it('keeps overlapping identities independent through edits and subsequent refreshes', () => {
    const subs = [
      source('a', '香港→日本', '其他', '套餐到期 HK'),
      source('b', '香港→日本'),
      { ...source('c', 'US'), disabled: true },
    ]
    const preview = previewRegions(subs, ['b', 'a', 'a', 'c'], [])
    expect(preview).toMatchObject({ total: 4, matched: 2 })
    expect(preview.notices).toHaveLength(1)
    expect(preview.unmatched).toHaveLength(1)
    expect(preview.conflicts).toHaveLength(2)
    const hk = regionDraft(preview.rows[0]!, '香港', new Set([preview.conflicts[0]!.node.key]))
    const jp = regionDraft(preview.rows[1]!, '日本', new Set())
    expect(hk.subscription_ids).toEqual(['a', 'b', 'c'])
    expect(resolveNodeGroup(hk, subs).nodes.map((n) => n.subscription.id)).toEqual(['b'])
    expect(resolveNodeGroup(jp, subs).nodes).toHaveLength(2)
    subs[0] = source('a', '香港改名', 'HK03')
    expect(resolveNodeGroup(hk, subs).nodes.map((n) => n.proxy.tag)).toEqual(['HK03', '香港→日本'])
    expect(previewRegions(subs, ['a', 'b', 'c'], [hk]).rows[0]?.existing).toEqual([hk])
  })
})
