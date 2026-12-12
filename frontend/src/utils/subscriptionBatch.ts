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
