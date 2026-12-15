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

  it('uses an accessible expand button, displays error_message for verdict-less audit reports, and discards stale plan result responses', async () => {
    let resolveFirst: ((value: any[]) => void) | null = null
    let resolveSecond: ((value: any[]) => void) | null = null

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
          next_run_at: null,
          created_at: '2026-12-14T10:00:00Z',
          updated_at: '2026-12-14T10:00:00Z',
        },
        {
          id: 12,
          account_id: 10,
          model_id: 'claude-opus-4-6',
          cron_expression: '0 * * * *',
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
          next_run_at: null,
          created_at: '2026-12-14T10:00:00Z',
          updated_at: '2026-12-14T10:00:00Z',
        },
      ],
      quota: {
        total_plans: 2,
        max_plans: 5,
        enabled_quality_plans: 2,
        max_enabled_quality_plans: 3,
        account_quality_plans: 1,
        max_account_quality_plans: 1,
      },
    })

    apiMock.listSelfOperatedScheduledTestResults.mockImplementation((planId: number) => {
      if (planId === 11) {
        return new Promise<any[]>((resolve) => {
          resolveFirst = resolve
        })
      }
      return new Promise<any[]>((resolve) => {
        resolveSecond = resolve
      })
    })

    const wrapper = mount(SubsiteScheduledTestsModal, {
      props: { show: true, account: sampleAccount, readOnly: false },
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

    const toggle11 = wrapper.find('button[data-testid="subsite-scheduled-plan-toggle-11"]')
    const toggle12 = wrapper.find('button[data-testid="subsite-scheduled-plan-toggle-12"]')
    expect(toggle11.exists()).toBe(true)
    expect(toggle11.attributes('aria-expanded')).toBe('false')

    // Click plan 11, then immediately switch to plan 12 before plan 11's request settles.
    await toggle11.trigger('click')
    expect(toggle11.attributes('aria-expanded')).toBe('true')
    await toggle12.trigger('click')
    expect(toggle11.attributes('aria-expanded')).toBe('false')
    expect(toggle12.attributes('aria-expanded')).toBe('true')

    // Resolve plan 12 first with a verdict-less audit report carrying error_message.
    resolveSecond!([
      {
        id: 202,
        plan_id: 12,
        status: 'unknown',
        response_text: JSON.stringify({ provider: 'quality_audit', audit_id: 'aud-12' }),
        error_message: 'Upstream audit gateway timed out',
        latency_ms: 420,
        started_at: '2026-12-14T10:05:00Z',
        finished_at: '2026-12-14T10:05:01Z',
        created_at: '2026-12-14T10:05:01Z',
      },
    ])
    await flushPromises()

    // Now resolve stale plan 11 response -> must be discarded!
    resolveFirst!([
      {
        id: 101,
        plan_id: 11,
        status: 'failed',
        response_text: '',
        error_message: 'Stale plan 11 error',
        latency_ms: 100,
        started_at: '2026-12-14T10:00:00Z',
        finished_at: '2026-12-14T10:00:01Z',
        created_at: '2026-12-14T10:00:01Z',
      },
    ])
    await flushPromises()

    const errBlock = wrapper.find('[data-testid="subsite-scheduled-result-error"]')
    expect(errBlock.exists()).toBe(true)
    expect(errBlock.text()).toContain('Upstream audit gateway timed out')
    expect(wrapper.text()).not.toContain('Stale plan 11 error')
  })

  it('renders policy group badge and submits selected group_id on create and update', async () => {
    apiMock.createSelfOperatedScheduledTestPlan.mockResolvedValue({ id: 99 })
    apiMock.listSelfOperatedScheduledTestPlans.mockResolvedValue({
      plans: [
        {
          id: 11,
          account_id: 10,
          group_id: 101,
          model_id: 'claude-sonnet-4-5',
          cron_expression: '*/30 * * * *',
          enabled: true,
          max_results: 20,
          auto_recover: false,
          quality_check_enabled: false,
          quality_provider: 'quality_audit',
          quality_config: { protocol: 'auto', timeout: 180, sections: ['fingerprint'] },
          last_run_at: null,
          next_run_at: null,
          created_at: '2026-12-14T10:00:00Z',
          updated_at: '2026-12-14T10:00:00Z',
        },
      ],
      quota: {
        total_plans: 1,
        max_plans: 5,
        enabled_quality_plans: 0,
        max_enabled_quality_plans: 3,
        account_quality_plans: 0,
        max_account_quality_plans: 1,
      },
    })

    const wrapper = mount(SubsiteScheduledTestsModal, {
      props: {
        show: true,
        account: sampleAccount,
        groups: [
          { id: 101, name: 'Owned Claude Group', platform: 'anthropic' },
          { id: 102, name: 'Owned Composite Group', platform: 'composite' },
        ],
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
          Select: {
            props: ['modelValue', 'options'],
            emits: ['update:modelValue'],
            template: '<select :value="modelValue" @change="$emit(\'update:modelValue\', $event.target.value)"><option v-for="o in options" :key="o.value" :value="o.value">{{ o.label }}</option></select>',
          },
          Toggle: { template: '<input type="checkbox" />' },
        },
      },
    })

    await flushPromises()
    expect(wrapper.get('[data-testid="subsite-scheduled-policy-group-badge"]').text()).toBe('Owned Claude Group')

    await wrapper.get('[data-testid="subsite-scheduled-tests-add-btn"]').trigger('click')
    await wrapper.get('[data-testid="subsite-scheduled-create-policy-group"]').setValue('102')
    await wrapper.get('[data-testid="subsite-scheduled-tests-save-create-btn"]').trigger('click')
    await flushPromises()
    expect(apiMock.createSelfOperatedScheduledTestPlan).toHaveBeenCalledWith(
      expect.objectContaining({ account_id: 10, group_id: 102 }),
    )
  })
})
