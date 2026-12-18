import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { it, expect } from 'vitest'

import type { SubscriptionOutcome, WorkflowPreview } from '@/bridge/app'

import { selectorIdentities } from '@/utils/nodePreferences'
import { indexSelectors } from '@/utils/selectorCatalog'
import {
  subscriptionSummaryText,
  webWorkflowResult,
  workflowEligible,
  workflowStatus,
  type BatchReport,
} from '@/utils/subscriptionBatch'
const fixture = JSON.parse(
  readFileSync(join(process.cwd(), '../bridge/testdata/selector-identity.json'), 'utf8'),
)
it('shares the verified tag, member type and ordered upstream graph with the Go planner', () => {
  expect(selectorIdentities(fixture.config, new Map(fixture.nodes), new Map())).toEqual(
    fixture.selectors,
  )
  expect(indexSelectors(fixture.selectors)).toEqual(fixture.indexed)
  const config = structuredClone(fixture.config)
  config.outbounds[5].detour = 'B'
  expect(selectorIdentities(config, new Map(fixture.nodes), new Map())[1]?.members[1]?.key).toBe('')
})
const preview: WorkflowPreview = {
  id: 'test',
  executor: 'web',
  application: 'web',
  subscriptionRevision: 'r',
  token: 'once',
  items: [
    { id: 'a', requestMode: 'file', afterUpdate: 'apply-test', executor: 'web' },
    { id: 'b', requestMode: 'none', afterUpdate: 'apply', executor: 'server' },
  ],
}
const good: BatchReport = {
  batchId: 'test',
  items: [
    { id: 'a', state: 'updated', retryable: false },
    { id: 'b', state: 'updated', retryable: false },
  ],
  changedIds: ['a', 'b'],
}
it('applies only the exact set and probes sources which allow it', () => {
  expect(webWorkflowResult(preview, good)).toEqual({
    apply: true,
    tests: ['a'],
    retry: [],
    review: false,
  })
  for (const p of [
    { ...preview, application: 'save' as const },
    { ...preview, application: 'review' as const },
    { ...preview, items: preview.items.map((i) => ({ ...i, afterUpdate: 'save' as const })) },
  ]) {
    expect(webWorkflowResult(p, good)).toMatchObject({ apply: false, tests: [] })
  }
  expect(webWorkflowResult(preview, { ...good, changedIds: [] })).toMatchObject({
    apply: false,
    tests: [],
  })
  expect(
    webWorkflowResult(preview, { ...good, items: [good.items[0]!, good.items[0]!] }),
  ).toMatchObject({ apply: false, review: true })
})
it('only retries confirmed source failures without script side effects', () => {
  const partial: BatchReport = {
    ...good,
    items: [good.items[0]!, { id: 'b', state: 'failed', reason: 'request', retryable: true }],
    changedIds: ['a'],
  }
  expect(webWorkflowResult(preview, partial)).toEqual({
    apply: false,
    tests: [],
    retry: ['b'],
    review: false,
  })
  expect(
    webWorkflowResult(
      { ...preview, items: preview.items.map((r) => ({ ...r, script: true })) },
      partial,
    ).retry,
  ).toEqual([])
  for (const reason of ['unknown', 'rollback', 'session', 'conflict']) {
    partial.items[1]!.reason = reason
    expect(webWorkflowResult(preview, partial)).toEqual({
      apply: false,
      tests: [],
      retry: [],
      review: true,
    })
  }
  const subs = [
    { id: 'a', type: 'File' },
    { id: 'b', type: 'Http', disabled: true },
    { id: 'c', type: 'Http' },
  ] as App.Subscription[]
  expect(workflowEligible(preview, subs)).toEqual(['a'])
  const viaCore = {
    ...preview,
    items: preview.items.map((r) => ({ ...r, requestMode: 'kernel' as const })),
  }
  expect(workflowEligible(viaCore, subs, false)).toEqual([])
  expect(workflowEligible(viaCore, subs, true)).toEqual(['a'])
  expect(
    workflowEligible(
      { ...preview, items: preview.items.map((i) => ({ ...i, executor: 'blocked' as const })) },
      subs,
    ),
  ).toEqual([])
})

it('never presents a failed, ambiguous or partial browser update as complete', () => {
  const failed: BatchReport = {
    ...good,
    changedIds: [],
    items: good.items.map((row) => ({ ...row, state: 'failed', reason: 'request' })),
  }
  expect(workflowStatus(preview, failed)).toBe('subscribes.apply.allFailed')
  failed.items[0] = good.items[0]!
  expect(workflowStatus(preview, failed)).toBe('batch.partial')
  failed.items[1]!.reason = 'unknown'
  expect(workflowStatus(preview, failed)).toBe('batch.review')
  expect(workflowStatus(preview, good)).toBe('workflow.pending')
  expect(workflowStatus({ ...preview, application: 'save' }, good)).toBe('workflow.saved')
  expect(workflowStatus(preview, { ...good, changedIds: [] })).toBe('workflow.unchanged')
})

it('uses the same result codes as the backend for notifications and never invents counts for uncertain writes', async () => {
  const cases = JSON.parse(
    readFileSync(join(process.cwd(), '../bridge/testdata/subscription-outcomes.json'), 'utf8'),
  )
  const languages = [
    (await import('@/lang/locale/en')).default,
    (await import('@/lang/locale/zh')).default,
  ]
  for (const row of cases) {
    const [saved, failed, skipped, uncommitted] = row.counts
    const summary: SubscriptionOutcome = {
      ...row,
      batchId: 'batch',
      counts: { total: row.items.length, saved, failed, skipped, uncommitted, unchanged: 0 },
    }
    const text = subscriptionSummaryText(summary, (key, args) => key + '(' + args.join(',') + ')')
    expect(text).toContain('subscribes.apply.' + row.code + '(')
    if (row.commit === 'unknown') expect(text).not.toContain('totals')
    else expect(text).toContain('totals(' + row.counts.join(',') + ')')
    if (row.application?.reason) expect(text).toContain(row.application.reason)
    if (row.application?.tested) expect(text).toContain('checks(4,1,1)')
    for (const lang of languages) {
      expect(lang.subscribes.apply).toHaveProperty(row.code)
      expect(lang.service).toHaveProperty(row.state)
    }
  }
})
