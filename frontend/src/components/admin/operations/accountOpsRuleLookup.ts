type AccountRef = { account_id: number }

// Preserve both levels of first-match precedence: rule order within an ID,
// then member order within a group. Build only when the thresholds change.
export function accountOpsRuleLookup<T extends AccountRef>(rules?: readonly T[]) {
  const byID = new Map<number, T>()
  for (const rule of rules ?? []) {
    const id = rule.account_id
    if (!byID.has(id)) byID.set(id, rule)
  }

  return (members: readonly (number | AccountRef)[]): T | undefined => {
    for (const member of members) {
      const rule = byID.get(typeof member === 'number' ? member : member.account_id)
      if (rule) return rule
    }
    return undefined
  }
}
