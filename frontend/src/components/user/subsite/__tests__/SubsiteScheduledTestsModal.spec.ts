import { flushPromises, mount } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import SubsiteScheduledTestsModal from '../SubsiteScheduledTestsModal.vue'

const { apiMock, showSuccessMock, showErrorMock } = vi.hoisted(() => ({
  apiMock: {
    listSelfOperatedScheduledTestPlans: vi.fn(),
    createSelfOperatedScheduledTestPlan: vi.fn(),
    updateSelfOperatedScheduledTestPlan: vi.fn(),
    deleteSelfOperatedScheduledTestPlan: vi.fn(),
    listSelfOperatedScheduledTestResults: vi.fn(),
    getSelfOperatedAccountModels: vi.fn(),
  },
  showSuccessMock: vi.fn(),
  showErrorMock: vi.fn(),
}))

vi.mock('@/api/subsiteAdmin', () => ({
  subsiteAdminAPI: apiMock,
}))

vi.mock('vue-i18n', () => ({
  createI18n: () => ({
    global: {
      t: (key: string) => key,
      locale: { value: 'en' },
    },
  }),
  useI18n: () => ({
    t: (key: string, params?: Record<string, unknown>) =>
      params ? `${key}:${JSON.stringify(params)}` : key,
    locale: { value: 'en' },
  }),
}))

vi.mock('@/stores', () => ({
  useAppStore: () => ({
    showSuccess: showSuccessMock,
    showError: showErrorMock,
  }),
}))

const sampleAccount = {
  id: 10,
  name: 'Self Direct API',
  platform: 'anthropic',
  type: 'apikey',
  status: 'active',
  parent_account_id: null,
} as any

describe('SubsiteScheduledTestsModal', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    apiMock.getSelfOperatedAccountModels.mockResolvedValue([{ id: 'claude-sonnet-4-5' }])
    apiMock.listSelfOperatedScheduledTestPlans.mockResolvedValue({
      plans: [
        {
          id: 11,
          account_id: 10,
          model_id: 'claude-sonnet-4-5',
          cron_expression: '*/30 * * * *',
          enabled: true,
          max_results: 20,
          auto_recover: true,
          quality_check_enabled: true,
          quality_provider: 'quality_audit',
          quality_config: {
            protocol: 'anthropic',
            timeout: 180,
            sections: ['fingerprint'],
            stop_condition: { match: 'any', expected_model: '', rules: [{ type: 'fingerprint_mismatch' }] },
          },
          last_run_at: null,
          next_run_at: '2026-12-14T10:30:00Z',
          created_at: '2026-12-14T10:00:00Z',
          updated_at: '2026-12-14T10:00:00Z',
        },
      ],
      quota: {
        total_plans: 2,
        max_plans: 5,
        enabled_quality_plans: 1,
        max_enabled_quality_plans: 3,
        account_quality_plans: 1,
        max_account_quality_plans: 1,
      },
    })
  })

  it('renders quota badge and never exposes base_url or sister-brand copy', async () => {
    const wrapper = mount(SubsiteScheduledTestsModal, {
      props: {
        show: true,
        account: sampleAccount,
        readOnly: false,
      },
      global: {
        stubs: {
          BaseDialog: { template: '<div><slot /></div>' },
          ConfirmDialog: { template: '<div />' },
          UBadge: { template: '<span><slot /></span>' },
          UButton: { props: ['label', 'disabled'], template: '<button :disabled="disabled" @click="$emit(\'click\')">{{ label }}<slot /></button>' },
          UInput: { template: '<input />' },
          UFormField: { template: '<div><slot /></div>' },
          UCheckbox: { template: '<input type="checkbox" />' },
          UIcon: { template: '<span />' },
          Select: { template: '<select />' },
          Toggle: { template: '<input type="checkbox" />' },
        },
      },
    })

    await flushPromises()

    // Open edit form on plan 11 so real ChanshuiStopConditions renders in DOM.
    const editBtn = wrapper.find('button[aria-label="subsiteAdmin.selfOperated.scheduledTests.editPlan"]')
    expect(editBtn.exists()).toBe(true)
    await editBtn.trigger('click')
    await flushPromises()

    expect(apiMock.listSelfOperatedScheduledTestPlans).toHaveBeenCalledWith(10)
    const html = wrapper.html()
    expect(html).toContain('"used":2,"max":5')
    expect(html).toContain('data-testid="quality-stop-conditions"')
    expect(html).toContain('data-testid="quality-stop-rule"')
    expect(html.toLowerCase()).not.toContain('chanshui')
    expect(html).not.toContain('掺水')
    expect(html).not.toContain('base_url')
  })
})
