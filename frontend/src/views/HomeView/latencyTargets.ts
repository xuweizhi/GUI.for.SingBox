import type { CoreApiProxy } from '@/types/kernel'

import { isDelayTestableNode } from './nodeController'

export type TestScope = 'group' | 'visible' | 'failed'
export function latencyTargets(
  scope: TestScope,
  members: string[],
  visible: string[],
  proxies: Record<string, CoreApiProxy>,
  busy: Set<string>,
  failed: (name: string) => boolean,
) {
  const allowed = new Set(members)
  const source = scope === 'group' ? allowed : new Set(visible)
  const names: string[] = []
  let skipped = 0
  for (const name of source) {
    if (
      !allowed.has(name) ||
      !isDelayTestableNode(name, proxies[name]) ||
      busy.has(name) ||
      (scope === 'failed' && !failed(name))
    )
      skipped++
    else names.push(name)
  }
  return { names, skipped }
}
