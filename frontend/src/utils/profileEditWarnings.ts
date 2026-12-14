import { equal } from './mergeEdits'

export function detachedMembers(original: App.Profile, edited: App.Profile) {
  const result: string[] = []
  for (const strategy of original.outbounds) {
    const next = edited.outbounds.find((entry) => entry.id === strategy.id)
    for (const member of strategy.outbounds) {
      if (member.type === 'Built-in' || member.type === 'Native') continue
      if (!next?.outbounds.some((ref) => ref.type === member.type && ref.id === member.id))
        result.push(`${strategy.tag} / ${member.tag || member.id}`)
    }
  }
  return result
}

// Report only paths, never field values (credentials may appear anywhere in a raw config).
export function lostConfigPaths(source: Recordable, generated: Recordable, limit = 12) {
  const paths: string[] = []
  const visit = (input: unknown, output: unknown, path: string) => {
    if (input === output || paths.length >= limit) return
    if (Array.isArray(input) && Array.isArray(output)) {
      const byTag = new Map(output.filter((entry) => entry?.tag).map((entry) => [entry.tag, entry]))
      input.forEach((entry, index) =>
        visit(entry, entry?.tag ? byTag.get(entry.tag) : output[index], `${path}[${index}]`),
      )
    } else if (
      input &&
      output &&
      typeof input === 'object' &&
      typeof output === 'object' &&
      !Array.isArray(input) &&
      !Array.isArray(output)
    ) {
      for (const [key, value] of Object.entries(input)) {
        visit(
          value,
          Object.hasOwn(output, key) ? (output as Recordable)[key] : undefined,
          path ? `${path}.${key}` : key,
        )
      }
    } else if (!equal(input, output)) paths.push(path)
  }
  visit(source, generated, '')
  return paths
}
