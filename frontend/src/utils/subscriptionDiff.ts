type Nodes = App.Subscription['proxies']

function canonical(value: unknown): string {
  return JSON.stringify(value, (_, item) =>
    item && typeof item === 'object' && !Array.isArray(item)
      ? Object.fromEntries(
          Object.keys(item)
            .sort()
            .map((k) => [k, item[k]]),
        )
      : item,
  )
}
function params(node: Recordable | undefined) {
  if (!node) return undefined
  return canonical(
    Object.fromEntries(
      Object.entries(node).filter(([k]) => !['tag', '__tmp__id__', '__id__'].includes(k)),
    ),
  )
}
export function hasChanges(diff: App.SubscriptionDiff) {
  return Boolean(
    diff.added.length ||
    diff.removed.length ||
    diff.changed.length ||
    diff.renamed.length ||
    diff.dns ||
    diff.reordered,
  )
}

export function diffSubscription(
  before: Nodes,
  oldCache: Recordable[],
  after: Nodes,
  cache: Recordable[],
  oldDns: unknown,
  newDns: unknown,
  previous: string | App.SubscriptionDiff | undefined,
  version: string,
): App.SubscriptionDiff {
  const a = new Map(before.map((node, i) => [node.id, i]))
  const b = new Set(after.map((node) => node.id))
  const diff: App.SubscriptionDiff = {
    version,
    added: [],
    removed: before.filter((node) => !b.has(node.id)).map((node) => node.id),
    renamed: [],
    changed: [],
    alsoRenamed: [],
    dns: canonical(oldDns ?? null) !== canonical(newDns ?? null),
    reordered: false,
  }
  let last = -1
  after.forEach((node, i) => {
    const old = a.get(node.id)
    if (old === undefined) {
      diff.added.push(node.id)
      return
    }
    if (old < last) diff.reordered = true
    last = old
    const renamed = before[old]!.tag !== node.tag
    if (!oldCache[old] || params(oldCache[old]) !== params(cache[i])) {
      diff.changed.push(node.id)
      if (renamed) diff.alsoRenamed.push(node.id)
    } else if (renamed) diff.renamed.push(node.id)
  })
  const previousVersion = typeof previous === 'string' ? previous : previous?.version
  if (previousVersion && !hasChanges(diff)) {
    diff.version = previousVersion
    if (typeof previous === 'object' && (previous.versionChanged || hasChanges(previous)))
      diff.versionChanged = true
  }
  return diff
}

export function isPendingVersion(diff: App.SubscriptionDiff | undefined, installed?: string) {
  return (
    !!diff?.version &&
    diff.version !== installed &&
    !!(installed || diff.versionChanged || hasChanges(diff))
  )
}

export function changedSubscriptionIds(previous: App.Subscription[], next: App.Subscription[]) {
  const old = new Map(previous.map((s) => [s.id, s]))
  const ids = new Set(previous.map((s) => s.id))
  for (const item of next) {
    const prev = old.get(item.id)
    if (!prev) {
      ids.add(item.id)
      continue
    }
    const shape = (s: App.Subscription) =>
      canonical([
        s.name,
        s.disabled,
        s.path,
        s.proxies,
        s.importedDns,
        s.preferOutboundDns,
        s.outboundDns,
      ])
    if (
      shape(prev) === shape(item) &&
      (item.lastDiff
        ? !isPendingVersion(item.lastDiff, prev.lastDiff?.version)
        : item.updateTime === prev.updateTime)
    )
      ids.delete(item.id)
  }
  return [...ids]
}
