import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import OpsAutomationView from '../OpsAutomationView.vue'
import HelpTooltip from '@/components/common/HelpTooltip.vue'
import * as api from '@/api/admin/opsAutomation'
import * as groupsApi from '@/api/admin/groups'
vi.mock('vue-i18n', () => ({ useI18n: () => ({ t: (key: string) => key }) }))
vi.mock('@/components/layout/AppLayout.vue', () => ({ default: { template: '<main><slot /></main>' } }))
vi.mock('@/components/common/GroupSelector.vue', () => ({ default: { props: ['modelValue', 'groups'], template: '<div />' } }))
vi.mock('@/api/admin/groups', () => ({ getAll: vi.fn().mockResolvedValue([]) }))
vi.mock('@/api/admin/opsAutomation', () => ({ getAutomation: vi.fn(), saveAutomation: vi.fn() }))
const config = (): api.OpsAutomationConfig => ({ revision: '', updated_at: '', oauth_fallback: { enabled: false, group_ids: [], minimum_quality: 1, minimum_quota_percent: 10, maximum_load_percent: 90 }, admission: { enabled: false, platforms: [], model: '' }, oauth: [{ enabled: false, platform: 'openai', concurrency: 3, priority: 50, load_factor: 1, group_ids: [] }], ramp: { enabled: false, group_ids: [], successes_per_step: 20, step: 1, maximum: 100, cooldown_seconds: 60 }, ranking: { enabled: false, group_ids: [], mode: 'balanced', window_minutes: 60, minimum_samples: 10, quality_weight: 30, latency_weight: 45, cost_weight: 25 } })
beforeEach(() => { vi.resetAllMocks(); vi.mocked(api.getAutomation).mockResolvedValue(config()); vi.mocked(groupsApi.getAll).mockResolvedValue([]) })
describe('account automation', () => {
  it('keeps all policies disabled initially and requires an explicit save', async () => {
    const w = mount(OpsAutomationView); await flushPromises()
    expect(w.findAll('[role="switch"]')).toHaveLength(5)
    for (const box of w.findAll('[role="switch"]')) expect(box.attributes('aria-checked')).toBe('false')
    expect(api.saveAutomation).not.toHaveBeenCalled()
    expect(w.findAllComponents(HelpTooltip).some(c => c.props('content') === 'opsAutomation.oauthHint')).toBe(true)
    expect(w.text()).toContain('opsAutomation.rankingHint')
    w.unmount()
  })
  it('keeps numeric edits local and submits the same automation payload on explicit save', async () => {
    const w = mount(OpsAutomationView); await flushPromises()
    await w.get('input[aria-label="opsAutomation.concurrency"]').setValue('6')
    expect(api.saveAutomation).not.toHaveBeenCalled()
    await w.find('form').trigger('submit'); await flushPromises()
    const expected = config(); expected.oauth[0].concurrency = 6
    expect(api.saveAutomation).toHaveBeenCalledWith(expected)
    w.unmount()
  })
  it('retains the loaded configuration after a failed refresh', async () => {
    const w = mount(OpsAutomationView); await flushPromises()
    vi.mocked(api.getAutomation).mockRejectedValueOnce(new Error('temporary'))
    await w.findAll('button').find(b => b.text() === 'opsAutomation.refresh')!.trigger('click'); await flushPromises()
    expect(w.text()).toContain('opsAutomation.oauth'); expect(w.find('form').exists()).toBe(true)
    w.unmount()
  })
})
