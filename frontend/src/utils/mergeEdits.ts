// Settings and profiles contain JSON values. Lists are ordered and must be
// edited as a unit. Do not merge entries by their array position.
const record = (value: unknown): value is Record<string, unknown> =>
  !!value && typeof value === 'object' && !Array.isArray(value)

export const equal = (a: unknown, b: unknown): boolean => {
  if (a === b) return true
  if (Array.isArray(a) && Array.isArray(b))
    return a.length === b.length && a.every((item, i) => equal(item, b[i]))
  return (
    record(a) &&
    record(b) &&
    Object.keys(a).length === Object.keys(b).length &&
    Object.keys(a).every((key) => Object.hasOwn(b, key) && equal(a[key], b[key]))
  )
}

export class EditConflict extends Error {
  constructor() {
    super('This field changed in another session. Your draft has not been saved.')
  }
}

export function mergeEdits<T>(base: T, draft: T, current: T): T {
  const merge = (old: unknown, local: unknown, remote: unknown): unknown => {
    if (equal(old, local)) return remote
    if (equal(old, remote) || equal(local, remote)) return local
    if (!record(old) || !record(local) || !record(remote)) throw new EditConflict()
    const keys = new Set([...Object.keys(local), ...Object.keys(remote)])
    const entries: [string, unknown][] = []
    for (const key of keys) {
      const field = (obj: Record<string, unknown>) =>
        Object.hasOwn(obj, key) ? obj[key] : undefined
      const value = merge(field(old), field(local), field(remote))
      if (value !== undefined) entries.push([key, value])
    }
    return Object.fromEntries(entries)
  }
  return merge(base, draft, current) as T
}
