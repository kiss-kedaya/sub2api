import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { defineComponent, h, nextTick, ref } from 'vue'
import ScheduledTestsPanel from '../ScheduledTestsPanel.vue'

enableAutoUnmount(afterEach)

const { listByAccount, listResults, create, update } = vi.hoisted(() => ({
  listByAccount: vi.fn(),
  listResults: vi.fn(),
  create: vi.fn(),
  update: vi.fn(),
}))

vi.mock('@/api/admin', () => ({ adminAPI: { scheduledTests: { listByAccount, listResults, create, update } } }))
vi.mock('@/stores/app', () => ({ useAppStore: () => ({ showError: vi.fn(), showSuccess: vi.fn() }) }))
vi.mock('vue-i18n', async (importOriginal) => ({
  ...await importOriginal<typeof import('vue-i18n')>(),
  useI18n: () => ({ t: (key: string) => key })
}))

describe('ScheduledTestsPanel quality results', () => {
  it('loads and polls on each v-if mount without a watcher error or an orphan timer', async () => {
    vi.useFakeTimers()
    const visibility = vi.spyOn(document, 'visibilityState', 'get').mockReturnValue('visible')
    const visible = ref(false)
    const accountId = ref(2)
    const onError = vi.fn()
    const plan = { id: 1, account_id: 2, model_id: 'first-mount-plan', enabled: true, max_results: 20 }
    listByAccount.mockReset().mockResolvedValue([plan])
    const parent = defineComponent({
      setup: () => () => visible.value
        ? h(ScheduledTestsPanel, { show: true, accountId: accountId.value, modelOptions: [] })
        : null,
    })
    const wrapper = mount(parent, { global: {
      stubs: { BaseDialog: { template: '<div><slot /></div>' }, ConfirmDialog: true },
      config: { errorHandler: onError },
    } })
    try {
      await flushPromises()
      expect(listByAccount).not.toHaveBeenCalled()
      visible.value = true
      await flushPromises()
      expect(listByAccount).toHaveBeenCalledTimes(1)
      expect(listByAccount).toHaveBeenLastCalledWith(2)
      expect(wrapper.text()).toContain('first-mount-plan')
      await vi.advanceTimersByTimeAsync(15000)
      expect(listByAccount).toHaveBeenCalledTimes(2)

      visible.value = false
      await nextTick()
      expect(wrapper.findComponent(ScheduledTestsPanel).exists()).toBe(false)
      await vi.advanceTimersByTimeAsync(30000)
      expect(listByAccount).toHaveBeenCalledTimes(2)

      accountId.value = 3
      listByAccount.mockResolvedValue([{ ...plan, id: 2, account_id: 3, model_id: 'reopened-plan' }])
      visible.value = true
      await flushPromises()
      expect(listByAccount).toHaveBeenCalledTimes(3)
      expect(listByAccount).toHaveBeenLastCalledWith(3)
      expect(wrapper.text()).toContain('reopened-plan')
      expect(wrapper.text()).not.toContain('first-mount-plan')
      await vi.advanceTimersByTimeAsync(15000)
      expect(listByAccount).toHaveBeenCalledTimes(4)
      expect(onError).not.toHaveBeenCalled()

      wrapper.unmount()
      expect(vi.getTimerCount()).toBe(0)
      await vi.advanceTimersByTimeAsync(30000)
      expect(listByAccount).toHaveBeenCalledTimes(4)
    } finally {
      wrapper.unmount()
      visibility.mockRestore()
      vi.useRealTimers()
    }
  })
  it('loads existing plans on its first mount already visible', async () => {
    listByAccount.mockReset().mockResolvedValue([{ id: 1, account_id: 2, model_id: 'first-open-model', enabled: true, max_results: 20 }])
    const wrapper = mount(ScheduledTestsPanel, { props: { show: true, accountId: 2, modelOptions: [] },
      global: { stubs: { BaseDialog: { template: '<div><slot /></div>' }, ConfirmDialog: true } } })
    await flushPromises()
    expect(listByAccount).toHaveBeenCalledTimes(1)
    expect(listByAccount).toHaveBeenCalledWith(2)
    expect(wrapper.text()).toContain('first-open-model')
    await wrapper.setProps({ accountId: 3 }); await flushPromises()
    expect(listByAccount).toHaveBeenLastCalledWith(3)
  })
  it('does not start polling when unmounted before the initial request finishes', async () => {
    vi.useFakeTimers()
    let finish!: (value: never[]) => void
    listByAccount.mockReset().mockImplementationOnce(() => new Promise(resolve => { finish = resolve }))
    const wrapper = mount(ScheduledTestsPanel, { props: { show: true, accountId: 2, modelOptions: [] },
      global: { stubs: { BaseDialog: { template: '<div><slot /></div>' }, ConfirmDialog: true } } })
    try {
      wrapper.unmount()
      finish([]); await flushPromises()
      expect(vi.getTimerCount()).toBe(0)
      await vi.advanceTimersByTimeAsync(30000)
      expect(listByAccount).toHaveBeenCalledTimes(1)
    } finally { vi.useRealTimers() }
  })
  it('does not reload unchanged reports or poll while the page is hidden', async () => {
    vi.useFakeTimers()
    const visibility = vi.spyOn(document, 'visibilityState', 'get').mockReturnValue('visible')
    const plan = { id: 1, account_id: 2, model_id: 'perf-model', enabled: true, max_results: 20, quality_provider: 'pelican', last_run_at: '2026-10-04T00:00:00Z' }
    listByAccount.mockReset().mockResolvedValue([plan])
    listResults.mockReset().mockResolvedValue([{ id: 3, plan_id: 1, status: 'success', response_text: '<html>fixture</html>' }])
    const wrapper = mount(ScheduledTestsPanel, { props: { show: false, accountId: 2, modelOptions: [] }, global: { stubs: { BaseDialog: { template: '<div><slot /></div>' }, ConfirmDialog: true } } })
    try {
      await wrapper.setProps({ show: true }); await flushPromises()
      await wrapper.findAll('div').find(el => el.classes().includes('cursor-pointer') && el.text().includes('perf-model'))!.trigger('click'); await flushPromises()
      expect(listResults).toHaveBeenCalledTimes(1)
      await vi.advanceTimersByTimeAsync(30000); await flushPromises()
      expect(listResults).toHaveBeenCalledTimes(1)
      listByAccount.mockResolvedValue([{ ...plan, last_run_at: '2026-10-04T00:05:00Z' }])
      listResults.mockResolvedValue([{ id: 4, plan_id: 1, status: 'success', response_text: '<html>new</html>' }])
      await vi.advanceTimersByTimeAsync(15000); await flushPromises()
      expect(listResults).toHaveBeenLastCalledWith(1, 20, 3)
      visibility.mockReturnValue('hidden')
      const before = listByAccount.mock.calls.length
      await vi.advanceTimersByTimeAsync(30000); await flushPromises()
      expect(listByAccount).toHaveBeenCalledTimes(before)
    } finally { wrapper.unmount(); visibility.mockRestore(); vi.useRealTimers() }
  })
  it('shows active audit progress instead of selecting old Pelican artwork after switching', async () => {
    listByAccount.mockResolvedValue([{ id: 1, account_id: 2, model_id: 'gpt-6-astra', cron_expression: '*/5 * * * *',
      enabled: true, max_results: 20, auto_recover: false, quality_check_enabled: true, quality_provider: 'chanshui',
      active_audit: { id: 'fixture-audit', status: 'running' } }])
    listResults.mockResolvedValue([{ id: 3, plan_id: 1, status: 'success', response_text: '<html>old pelican</html>', latency_ms: 2 }])
    const wrapper = mount(ScheduledTestsPanel, { props: { show: false, accountId: 2, modelOptions: [] },
      global: { stubs: { BaseDialog: { template: '<div><slot /></div>' }, ConfirmDialog: true } } })
    await wrapper.setProps({ show: true }); await flushPromises()
    await wrapper.findAll('div').find(el => el.classes().includes('cursor-pointer') && el.text().includes('gpt-6-astra'))!.trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="audit-progress"]').exists()).toBe(true)
    expect(wrapper.find('iframe').exists()).toBe(false)
    expect(wrapper.find('[data-testid="show-all-results"]').exists()).toBe(false)
  })
  it('loads and saves the provider and section selection when editing a plan', async () => {
    const plan = { id: 1, account_id: 2, model_id: 'gpt-test', cron_expression: '*/5 * * * *',
      enabled: true, max_results: 20, auto_recover: false, quality_check_enabled: true,
      quality_provider: 'chanshui', quality_config: { base_url: 'https://audit.example', protocol: 'auto', timeout: 120, sections: ['fingerprint', 'tools'] } }
    listByAccount.mockResolvedValue([plan])
    update.mockResolvedValue(plan)
    const wrapper = mount(ScheduledTestsPanel, {
      props: { show: false, accountId: 2, modelOptions: [] },
      global: { stubs: { BaseDialog: { template: '<div><slot /></div>' }, ConfirmDialog: true } },
    })
    await wrapper.setProps({ show: true }); await flushPromises()
    await wrapper.get('button[title="admin.scheduledTests.editPlan"]').trigger('click')
    expect((wrapper.get('[data-testid="chanshui-service-url"]').element as HTMLInputElement).value).toBe('https://audit.example')
    expect(wrapper.get('[role="checkbox"][data-section="tools"]').attributes('aria-checked')).toBe('true')
    await wrapper.findAll('button').find(button => button.text() === 'common.save')!.trigger('click')
    await flushPromises()
    expect(update).toHaveBeenCalledWith(1, expect.objectContaining({ quality_provider: 'chanshui', quality_config: expect.objectContaining(plan.quality_config) }))
    expect(JSON.stringify(update.mock.calls.at(-1))).not.toContain('api_key')
  })
  it('keeps inconclusive responses distinct from success and failure', async () => {
    listByAccount.mockResolvedValue([{
      id: 1, account_id: 2, model_id: 'quality-test-model',
      cron_expression: '*/5 * * * *', enabled: true, max_results: 20,
      auto_recover: false, quality_check_enabled: false, next_run_at: '2026-09-26T10:00:00Z'
    }])
    listResults.mockResolvedValue([{
      id: 3, plan_id: 1, status: 'unknown', latency_ms: 1000,
      response_text: '<html><body><svg></svg></body></html>',
      error_message: 'quality check inconclusive: rendered evaluation required',
      created_at: '2026-09-26T10:00:00Z'
    }])
    const wrapper = mount(ScheduledTestsPanel, {
      props: { show: false, accountId: 2, modelOptions: [] },
      global: { stubs: { BaseDialog: { template: '<div><slot /></div>' }, ConfirmDialog: true } }
    })
    await wrapper.setProps({ show: true })
    await flushPromises()
    const header = wrapper.findAll('div').find(el => el.classes().includes('cursor-pointer') && el.text().includes('quality-test-model'))
    expect(header).toBeDefined()
    await header!.trigger('click')
    await flushPromises()
    expect(listResults).toHaveBeenCalledWith(1, 20)
    expect(wrapper.text()).toContain('admin.scheduledTests.unknown')
    expect(wrapper.text()).not.toContain('admin.scheduledTests.success')
    expect(wrapper.text()).not.toContain('admin.scheduledTests.failed')
    expect(wrapper.text()).not.toContain('admin.scheduledTests.errorMessage')
    expect(wrapper.text()).toContain('rendered evaluation required')
    expect(wrapper.text()).toContain('#3')
    expect(wrapper.get('iframe').attributes('sandbox')).toBe('')
    expect(wrapper.get('iframe').attributes('referrerpolicy')).toBe('no-referrer')
  })

  it('marks only degradation-check plans with the quality badge', async () => {
    listByAccount.mockResolvedValue([
      {
        id: 1, account_id: 2, model_id: 'plain-model',
        cron_expression: '*/5 * * * *', enabled: true, max_results: 20,
        auto_recover: false, quality_check_enabled: false, next_run_at: null
      },
      {
        id: 2, account_id: 2, model_id: 'quality-model',
        cron_expression: '*/5 * * * *', enabled: true, max_results: 20,
        auto_recover: false, quality_check_enabled: true, next_run_at: null
      }
    ])
    listResults.mockResolvedValue([])
    const wrapper = mount(ScheduledTestsPanel, {
      props: { show: false, accountId: 2, modelOptions: [] },
      global: { stubs: { BaseDialog: { template: '<div><slot /></div>' }, ConfirmDialog: true } }
    })
    await wrapper.setProps({ show: true })
    await flushPromises()
    const badges = wrapper.findAll('span').filter(el => el.text() === 'admin.scheduledTests.qualityCheck')
    expect(badges).toHaveLength(1)
  })

  it('displays bound policy group badge and submits group_id on edit', async () => {
    const plan = {
      id: 9,
      account_id: 2,
      group_id: 42,
      model_id: 'claude-opus-5-5',
      cron_expression: '*/15 * * * *',
      enabled: true,
      max_results: 50,
      auto_recover: false,
      quality_check_enabled: false,
      quality_provider: 'chanshui'
    }
    listByAccount.mockReset().mockResolvedValue([plan])
    update.mockReset().mockResolvedValue({ ...plan, group_id: 77 })
    const wrapper = mount(ScheduledTestsPanel, {
      props: {
        show: true,
        accountId: 2,
        modelOptions: [{ value: 'claude-opus-5-5', label: 'claude-opus-5-5' }],
        groupOptions: [
          { value: '42', label: 'Primary Claude Group' },
          { value: '77', label: 'Mandatory Thinking Group' }
        ]
      },
      global: {
        stubs: {
          BaseDialog: { template: '<div><slot /></div>' },
          ConfirmDialog: true,
          Select: {
            props: ['modelValue', 'options'],
            emits: ['update:modelValue'],
            template: '<select :value="modelValue" @change="$emit(\'update:modelValue\', $event.target.value)"><option v-for="o in options" :key="o.value" :value="o.value">{{ o.label }}</option></select>'
          }
        }
      }
    })
    await flushPromises()
    expect(wrapper.get('[data-testid="scheduled-test-policy-group-badge"]').text()).toBe('Primary Claude Group')

    await wrapper.get('button[title="admin.scheduledTests.editPlan"]').trigger('click')
    const editSelect = wrapper.get('[data-testid="scheduled-test-edit-policy-group"]')
    expect((editSelect.element as HTMLSelectElement).value).toBe('42')
    await editSelect.setValue('77')
    await wrapper.findAll('button').find(button => button.text() === 'common.save')!.trigger('click')
    await flushPromises()
    expect(update).toHaveBeenCalledWith(9, expect.objectContaining({ group_id: 77 }))
  })
  it('shows probe reports for probe plans and filters other method history', async () => {
    const plan = {
      id: 1, account_id: 2, model_id: 'probe-model', cron_expression: '*/5 * * * *', enabled: true,
      max_results: 20, auto_recover: false, quality_check_enabled: true, quality_provider: 'probe', next_run_at: null,
    }
    listByAccount.mockReset().mockResolvedValue([plan])
    listResults.mockReset().mockResolvedValue([
      { id: 5, plan_id: 1, status: 'audit_pass', response_text: JSON.stringify({
        provider: 'probe', model: 'probe-model',
        probes: [{ id: 'tibo', status: 'pass', matched: true, critical: true, weight: 1, output: 'True', latency_ms: 3 }],
        verdict: { total: { score: 100, max: 100, complete: true } },
        decision: { status: 'audit_pass', reason: 'ok' },
      }) },
      { id: 4, plan_id: 1, status: 'audit_pass', response_text: JSON.stringify({ provider: 'chanshui', audit_id: 'old' }) },
      { id: 3, plan_id: 1, status: 'success', response_text: '<html>legacy artwork</html>' },
    ])
    const wrapper = mount(ScheduledTestsPanel, {
      props: { show: false, accountId: 2, modelOptions: [] },
      global: { stubs: { BaseDialog: { template: '<div><slot /></div>' }, ConfirmDialog: true } },
    })
    await wrapper.setProps({ show: true }); await flushPromises()
    await wrapper.findAll('div').find(el => el.classes().includes('cursor-pointer') && el.text().includes('probe-model'))!.trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="probe-audit-report"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="probe-total"]').text()).toBe('100 / 100')
    expect(wrapper.findAll('[data-testid="probe-result"]')).toHaveLength(1)
    expect(wrapper.text()).toContain('admin.scheduledTests.customProbe')
    expect(wrapper.find('iframe').exists()).toBe(false)
  })

  it('extracts fenced HTML for preview and edits drafts without mutating results', async () => {
    const plan = { id: 1, account_id: 2, model_id: 'html-model', cron_expression: '*/5 * * * *', enabled: true, max_results: 20, auto_recover: false, quality_check_enabled: false }
    const responseA = '说明文字\n```html\n<!DOCTYPE html>\n<html><body>A</body></html>\n```\n尾部说明'
    const responseB = 'not html at all'
    listByAccount.mockReset().mockResolvedValue([plan])
    listResults.mockReset().mockResolvedValue([
      { id: 7, plan_id: 1, status: 'success', response_text: responseA },
      { id: 6, plan_id: 1, status: 'success', response_text: responseB },
    ])
    const wrapper = mount(ScheduledTestsPanel, {
      props: { show: false, accountId: 2, modelOptions: [] },
      global: { stubs: { BaseDialog: { template: '<div><slot /></div>' }, ConfirmDialog: true } },
    })
    await wrapper.setProps({ show: true }); await flushPromises()
    await wrapper.findAll('div').find(el => el.classes().includes('cursor-pointer') && el.text().includes('html-model'))!.trigger('click')
    await flushPromises()
    expect(wrapper.get('iframe').attributes('srcdoc')).toBe('<!DOCTYPE html>\n<html><body>A</body></html>')
    expect(wrapper.get('iframe').attributes('sandbox')).toBe('')
    expect(wrapper.get('iframe').attributes('referrerpolicy')).toBe('no-referrer')

    await wrapper.findAll('button').find(b => b.text() === 'admin.scheduledTests.source')!.trigger('click')
    const editor = wrapper.get('[data-testid="scheduled-test-source-editor"]')
    expect((editor.element as HTMLTextAreaElement).value).toBe(responseA)
    await editor.setValue('固定后的源码')
    await wrapper.findAll('button').find(b => b.text() === 'admin.scheduledTests.preview')!.trigger('click')
    expect(wrapper.find('[data-testid="scheduled-test-preview-unavailable"]').exists()).toBe(true)
    await wrapper.findAll('button').find(b => b.text() === 'admin.scheduledTests.editSource')!.trigger('click')
    expect((wrapper.get('[data-testid="scheduled-test-source-editor"]').element as HTMLTextAreaElement).value).toBe('固定后的源码')

    await wrapper.find('[data-testid="scheduled-test-restore-original"]').trigger('click')
    expect((wrapper.get('[data-testid="scheduled-test-source-editor"]').element as HTMLTextAreaElement).value).toBe(responseA)
    await wrapper.findAll('button').find(b => b.text() === 'admin.scheduledTests.preview')!.trigger('click')
    expect(wrapper.get('iframe').attributes('srcdoc')).toBe('<!DOCTYPE html>\n<html><body>A</body></html>')

    // Switching to another result must use its own response, not the previous draft.
    const resultButtons = wrapper.findAll('button').filter(b => b.text().includes('#6'))
    await resultButtons[0].trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="scheduled-test-preview-unavailable"]').exists()).toBe(true)
    await wrapper.findAll('button').find(b => b.text() === 'admin.scheduledTests.source')!.trigger('click')
    expect((wrapper.get('[data-testid="scheduled-test-source-editor"]').element as HTMLTextAreaElement).value).toBe(responseB)
  })

})
