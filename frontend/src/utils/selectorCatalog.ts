export interface SelectorMember {
  tag: string
  kind: string
  key: string
  chain: string[]
}
export interface SelectorIdentity extends SelectorMember {
  members: SelectorMember[]
}
export interface IndexedSelector extends SelectorMember {
  memberIds: number[]
}

// Tags are unique in a verified outbound graph. Keep the full identity (including
// the detour chain) once, and keep the original order in each group's ID list.
// IDs start at 1 so JSON null and the zero value cannot select the first member.
export function indexSelectors(groups: SelectorIdentity[]) {
  const ids = new Map<string, number>()
  const selectorMembers: SelectorMember[] = []
  function memberId(member: SelectorMember) {
    const id = ids.get(member.tag)
    if (id !== undefined) {
      const prior = selectorMembers[id - 1]!
      if (
        prior !== member &&
        (prior.key !== member.key ||
          prior.kind !== member.kind ||
          prior.chain.length !== member.chain.length ||
          prior.chain.some((key, i) => key !== member.chain[i]))
      ) {
        throw new Error('Conflicting selector member identities')
      }
      return id
    }
    const next = selectorMembers.push(member)
    ids.set(member.tag, next)
    return next
  }
  const selectors = groups.map(({ members, ...identity }) => ({
    ...identity,
    memberIds: members.map(memberId),
  }))
  return { selectionVersion: 2 as const, selectorMembers, selectors }
}

// Runtime-only edits may still be based on a v1 catalog from an older core
// session. Transfer it with the same bounded representation as a fresh build.
export function transferCatalog(value: unknown): unknown {
  const catalog = value as {
    selectionVersion?: number
    selectors?: SelectorIdentity[]
    selectorMembers?: unknown
  }
  if (catalog?.selectionVersion !== 1 || !Array.isArray(catalog.selectors)) return value
  if (
    catalog.selectorMembers !== undefined ||
    catalog.selectors.some((group) => 'memberIds' in group)
  )
    throw new Error('Mixed selector catalog formats')
  return { ...catalog, ...indexSelectors(catalog.selectors) }
}
