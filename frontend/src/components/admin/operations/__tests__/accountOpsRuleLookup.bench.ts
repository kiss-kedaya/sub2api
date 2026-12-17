// From frontend/: node --experimental-strip-types src/components/admin/operations/__tests__/accountOpsRuleLookup.bench.ts
// Rule selection only, not DOM rendering. Up to 200 groups and 1,000 rules
// (account_ops_config.go). Every member has exactly one threshold.
import { computed, reactive } from 'vue'
import { accountOpsRuleLookup } from '../accountOpsRuleLookup.ts'

function run(groupCount: number, mixed: boolean) {
  const groups = Array.from({ length: groupCount }, (_, g) => {
    const ids = Array.from({ length: 5 }, (_, i) => 5 * g + i + 1)
    const oauth = mixed ? ids.slice(3).map(account_id => reactive({ account_id })) : []
    return { ids, oauth }
  })
  const config = reactive({
    balance_thresholds: groups.flatMap(g => g.ids.slice(0, mixed ? 3 : 5).map(account_id => ({ account_id, enabled: true, threshold: 5, unit: 'USD' }))),
    quota_thresholds: groups.flatMap(g => g.oauth.map(({ account_id }) => ({ account_id, enabled: true, threshold_percent: 80, window: 'weekly' })))
  })
  const original = () => computed(() => groups.flatMap(({ ids, oauth }) => [
    ids.map(id => config.balance_thresholds.find(rule => rule.account_id === id)).find(Boolean),
    oauth.map(account => config.quota_thresholds.find(rule => rule.account_id === account.account_id)).find(Boolean)
  ])).value
  const indexes = () => ({
    balance: computed(() => accountOpsRuleLookup(config.balance_thresholds)),
    quota: computed(() => accountOpsRuleLookup(config.quota_thresholds))
  })
  const cached = indexes()
  const indexed = (lookup = indexes()) => computed(() => groups.flatMap(({ ids, oauth }) => [
    lookup.balance.value(ids), lookup.quota.value(oauth)
  ])).value
  const reference = original()
  function measure(fn: () => typeof reference) {
    const start = performance.now()
    const result = fn()
    const elapsed = performance.now() - start
    if (result.length !== reference.length || result.some((rule, i) => rule !== reference[i])) throw new Error('Lookup mismatch')
    return elapsed
  }
  // Always recompute the group matches. Include building both maps in cold,
  // reuse the maps alone for an account refresh with unchanged config.
  const sample = () => [measure(original), measure(indexed), measure(() => indexed(cached))]
  sample()
  const timings = Array.from({ length: 5 }, sample)
  const [before, cold, warm] = [0, 1, 2].map(k => timings.map(row => row[k]).sort((a, b) => a - b)[2])
  console.log({ groupCount, mixed, before, cold, warm, coldSpeedup: before / cold, warmSpeedup: before / warm })
}

run(20, false)
run(200, false)
run(200, true)
