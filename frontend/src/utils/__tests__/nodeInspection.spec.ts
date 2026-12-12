import { describe, it, expect } from 'vitest'

import { fieldDifferences, canonical, inspectNodes, inspectionReport } from '@/utils/nodeInspection'

const a = {
  type: 'trojan',
  tag: 'A',
  server: 'private.example',
  server_port: 443,
  password: 'secret',
  tls: { enabled: true, server_name: 'hidden' },
  transport: { type: 'ws', path: '/path' },
}
function sub(rows: Recordable[], id = 'sub') {
  return {
    id,
    path: id,
    proxies: rows.map((n, i) => ({ tag: n.tag, type: n.type, id: String(i), kind: n._gui_kind })),
  } as App.Subscription
}
async function inspect(rows: Recordable[], subs = [sub(rows)]) {
  return (
    await inspectNodes(
      subs,
      async () => JSON.stringify(rows),
      new AbortController().signal,
      () => {},
    )
  ).findings
}
describe('node inspection', () => {
  it('compares fields without exposing values or custom header names', () => {
    const diff = fieldDifferences(a, { ...a, password: 'new-secret', 'user-secret': 'value' })
    expect(diff).toContainEqual({ name: 'password', different: true })
    expect(JSON.stringify(diff)).not.toMatch(/secret|hidden|private/)
  })
  it('only groups equal connection settings, including nested credentials and array order', async () => {
    const b = { ...a, tag: 'B', __tmp__id__: '2', tls: { server_name: 'hidden', enabled: true } }
    const results = await inspect([a, b])
    expect(results.map((x) => x.code)).toEqual(['same', 'same'])
    for (const patch of [
      { password: 'other' },
      { tls: { ...a.tls, server_name: 'other' } },
      { transport: { ...a.transport, path: '/other' } },
      { detour: 'B' },
      { domain_resolver: 'local' },
    ]) {
      expect((await inspect([a, { ...b, ...patch }])).some((r) => r.severity === 'duplicate')).toBe(
        false,
      )
    }
    expect(canonical([{ b: 0, a: 1 }, 2])).not.toBe(canonical([2, { a: 1, b: 0 }]))
    expect(inspectionReport(results)).not.toMatch(/private|secret|hidden|password|path/)
  })
  it('uses unique tags even when metadata order changes, isolates sources and endpoints', async () => {
    const b = { ...a, tag: 'B', server_port: 0 }
    expect(await inspect([a, b], [sub([b, a])])).toMatchObject([{ code: 'port', nodeId: '0' }])
    expect(
      (await inspect([a], [sub([a]), sub([a], 'two')])).every((r) => r.code === 'similar'),
    ).toBe(true)
    expect((await inspect([a, a])).every((r) => !r.canExclude && r.code === 'tag')).toBe(true)
    expect(await inspect([{ ...a, _gui_kind: 'endpoint' }])).toMatchObject([
      { code: 'endpoint', canExclude: false },
    ])
    expect(await inspect([a], [sub([b])])).toMatchObject([{ code: 'metadata', canExclude: false }])
  })
  it('cancels during a batch without returning actionable results', async () => {
    const rows = Array.from({ length: 201 }, (_, i) => ({ ...a, tag: String(i) }))
    const ctl = new AbortController()
    await expect(
      inspectNodes(
        [sub(rows)],
        async () => JSON.stringify(rows),
        ctl.signal,
        (i) => {
          if (i === 100) ctl.abort()
        },
      ),
    ).rejects.toMatchObject({ name: 'AbortError' })
  })
})
