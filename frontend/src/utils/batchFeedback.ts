import i18n from '@/lang'

import { message } from './interaction'

export function reportUpdates(results: { ok: boolean; result: string }[]) {
  const failures = results.filter((item) => !item.ok)
  const summary = i18n.global.t('common.updateSummary', [
    results.length - failures.length,
    failures.length,
  ])
  if (failures.length) {
    message.error([summary, ...failures.map(({ result }) => result)].join('\n'), 8000)
  } else {
    message.success(summary)
  }
}
