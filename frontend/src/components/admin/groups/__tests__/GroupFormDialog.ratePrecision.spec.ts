import { readFileSync } from 'node:fs'
import { dirname, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'

const here = dirname(fileURLToPath(import.meta.url))
const srcRoot = resolve(here, '../../../..')

function readComponent(relPath: string): string {
  return readFileSync(resolve(srcRoot, relPath), 'utf8')
}

describe('4-decimal rate multiplier input precision (#1218)', () => {
  it('GroupFormDialog uses step="0.0001" while preserving min constraints on rate_multiplier and peak_rate_multiplier', () => {
    const source = readComponent('components/admin/groups/GroupFormDialog.vue')

    expect(source).toMatch(
      /v-model\.number="formState\.rate_multiplier"[\s\S]*?type="number"[\s\S]*?step="0\.0001"[\s\S]*?min="0\.001"/,
    )
    expect(source).toMatch(
      /v-model\.number="formState\.peak_rate_multiplier"[\s\S]*?type="number"[\s\S]*?step="0\.0001"[\s\S]*?min="0"/,
    )
  })

  it('UpstreamRateGuardCard and BulkEditAccountModal use step="0.0001" for custom rate guard ceiling and account rate multiplier', () => {
    const guardSource = readComponent('components/account/UpstreamRateGuardCard.vue')
    expect(guardSource).toMatch(
      /v-model="maxRateInput"[\s\S]*?type="number"[\s\S]*?min="0"[\s\S]*?max="1000"[\s\S]*?step="0\.0001"/,
    )

    const bulkSource = readComponent('components/account/BulkEditAccountModal.vue')
    expect(bulkSource).toContain(
      'v-model.number="rateMultiplier" id="bulk-edit-rate-multiplier" type="number" min="0" step="0.0001"',
    )
    expect(bulkSource).toMatch(
      /v-model\.number="upstreamRateGuardMaxRate"[\s\S]*?type="number"[\s\S]*?min="0"[\s\S]*?max="1000"[\s\S]*?step="0\.0001"/,
    )
  })

  it('GroupRateMultipliersModal and UserAllowedGroupsModal use step="0.0001" for per-user rate multipliers', () => {
    const groupRatesSource = readComponent('components/admin/group/GroupRateMultipliersModal.vue')
    expect(groupRatesSource).toMatch(/v-model\.number="newRate"[\s\S]*?type="number"[\s\S]*?step="0\.0001"[\s\S]*?min="0"/)
    expect(groupRatesSource).toMatch(/v-model\.number="batchSetValue"[\s\S]*?type="number"[\s\S]*?step="0\.0001"[\s\S]*?min="0"/)
    expect(groupRatesSource).toMatch(/step="0\.0001"[\s\S]*?min="0\.001"[\s\S]*?row\.original\.rate_multiplier/)

    const userGroupsSource = readComponent('components/admin/user/UserAllowedGroupsModal.vue')
    const matches = userGroupsSource.match(/step="0\.0001"\s+min="0\.001"/g) ?? []
    expect(matches).toHaveLength(2)
  })
})
