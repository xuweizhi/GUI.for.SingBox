import { processedSubscriptionPath } from './subscriptionConfig'

export type BatchPhase = 'preparing' | 'fetching' | 'parsing' | 'saving' | 'done'
export type BatchProgress = (phase: BatchPhase, completed: number, total: number) => void
export interface BatchItem {
  id: string
  state: 'updated' | 'unchanged' | 'skipped' | 'failed' | 'conflict'
  reason?: string
  retryable: boolean
  diff?: App.SubscriptionDiff
}
export interface BatchReport {
  batchId: string
  items: BatchItem[]
  changedIds: string[]
}
export interface BatchRequest {
  workflowToken?: string
  batchId: string
  revision: string
  items: {
    id: string
    previous: string
    source?: string
    target: string
    cache?: string
    fields: Record<string, unknown>
  }[]
}
export type BatchResponse =
  | { ok: true; revision: string; diffs: Record<string, App.SubscriptionDiff> }
  | {
      ok: false
      code: 'invalid' | 'unsupported' | 'shared' | 'conflict' | 'save' | 'rollback' | 'oversize'
    }

export function skipReason(sub?: App.Subscription) {
  if (!sub) return 'missing'
  if (sub.disabled) return 'disabled'
  if (sub.type !== 'Http' && sub.type !== 'File') return 'manual'
  if (sub.updating) return 'busy'
}
export const retryTargets = (report: BatchReport) =>
  report.items.filter((item) => item.state === 'failed' && item.retryable).map((item) => item.id)

const writable = new Set([
  'proxies',
  'updateTime',
  'importedDns',
  'upload',
  'download',
  'total',
  'expire',
  'usageFields',
  'usageUpdatedAt',
  'usageSnapshotFields',
  'announcement',
  'announcementAt',
])

// Scripts which change source settings need the single-subscription editor.
// Only changed provider fields are sent. Never include the request URL or headers.
export function batchFields(before: App.Subscription, after: App.Subscription) {
  const processed = before.type === 'File' && before.url === before.path
  if (
    after.path !== before.path &&
    !(processed && after.path === processedSubscriptionPath(before.id, before.url))
  )
    return
  const fields: Record<string, unknown> = { proxies: after.proxies, updateTime: after.updateTime }
  for (const key of new Set([...Object.keys(before), ...Object.keys(after)]) as Set<
    keyof App.Subscription
  >) {
    if (['path', 'updating', 'lastDiff', 'proxies', 'updateTime'].includes(key)) continue
    if (JSON.stringify(before[key]) === JSON.stringify(after[key])) continue
    if (!writable.has(key) || (after[key] == null && key !== 'importedDns')) return
    fields[key] = after[key] ?? null
  }
  return fields
}

export function workflowEligible(
  preview: import('@/bridge/app').WorkflowPreview,
  items: App.Subscription[],
  coreProxyAvailable = true,
) {
  const ids = new Set(items.filter((s) => !skipReason(s)).map((s) => s.id))
  return preview.items
    .filter(
      (item) =>
        item.executor !== 'blocked' &&
        ids.has(item.id) &&
        (item.requestMode !== 'kernel' || coreProxyAvailable),
    )
    .map((item) => item.id)
}

// The browser needs a positive acknowledgement from every selected source.
// A lost response or a script side effect is never an automatic retry.
export function webWorkflowResult(
  preview: import('@/bridge/app').WorkflowPreview,
  report: BatchReport,
) {
  const expected = new Set(preview.items.map((row) => row.id))
  const exact =
    expected.size === report.items.length &&
    new Set(report.items.map((item) => item.id)).size === expected.size &&
    report.items.every((item) => expected.has(item.id)) &&
    report.changedIds.every((id) => expected.has(id))
  const review =
    !exact ||
    report.items.some((i) =>
      ['unknown', 'conflict', 'rollback', 'session'].includes(i.reason || ''),
    )
  const retry = review
    ? []
    : retryTargets(report).filter((id) => !preview.items.find((row) => row.id === id)?.script)
  const complete =
    !review &&
    preview.executor === 'web' &&
    report.items.every((row) => row.state === 'updated' || row.state === 'unchanged')
  const changed = preview.items.filter((item) => report.changedIds.includes(item.id))
  const apply =
    complete &&
    preview.application !== 'review' &&
    preview.application !== 'save' &&
    changed.length > 0 &&
    changed.every((item) => item.afterUpdate !== 'save')
  const tests = apply
    ? changed.filter((item) => item.afterUpdate === 'apply-test').map((item) => item.id)
    : []
  return { retry, review, apply, tests }
}

export function workflowStatus(
  preview: import('@/bridge/app').WorkflowPreview,
  report: BatchReport,
) {
  if (webWorkflowResult(preview, report).review) return 'batch.review'
  const saved = report.items.filter((row) => row.state === 'updated' || row.state === 'unchanged')
  if (!saved.length)
    return report.items.some((row) => row.state === 'failed')
      ? 'subscribes.apply.allFailed'
      : 'subscribes.apply.noTargets'
  if (saved.length !== report.items.length) return 'batch.partial'
  if (!report.changedIds.length) return 'workflow.unchanged'
  return preview.application === 'save' ? 'workflow.saved' : 'workflow.pending'
}

export function subscriptionSummaryText(
  summary: import('@/bridge/app').SubscriptionOutcome,
  t: (key: string, values: number[]) => string,
) {
  const { code, counts, application } = summary
  const label = (key: string, values: number[] = []) => t('subscribes.apply.' + key, values)
  return [
    code && label(code),
    application?.reason && application.reason !== code && label(application.reason),
    summary.commit !== 'unknown' &&
      label('totals', [counts.saved, counts.failed, counts.skipped, counts.uncommitted]),
    application?.selection && label(application.selection),
    application?.tested || application?.failed || application?.skipped
      ? label('checks', [
          application.tested || 0,
          application.failed || 0,
          application.skipped || 0,
        ])
      : '',
    summary.historyUnavailable && label('logUnavailable'),
  ]
    .filter(Boolean)
    .join('\n')
}
