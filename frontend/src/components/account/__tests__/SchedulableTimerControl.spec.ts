import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import USelect from '@nuxt/ui/components/Select.vue'
import SchedulableTimerControl from '../SchedulableTimerControl.vue'
import { setDialogDraftUserIdResolver } from '@/composables/useDialogDraft'

const { api, toast, SelectStub } = vi.hoisted(() => ({
  api: { list: vi.fn(), preview: vi.fn(), save: vi.fn(), cancel: vi.fn() },
  toast: { showSuccess: vi.fn(), showError: vi.fn() },
  // The app's shared Select (zone / day pickers); Nuxt UI's USelect (action) renders for real.
  SelectStub: {
    // Not "Select": findComponent would also match Nuxt UI's Select by that name.
    name: 'AppSelectStub',
    props: ['modelValue', 'options'],
    emits: ['update:modelValue'],
    template: '<button type="button" v-bind="$attrs" />'
  }
}))
vi.mock('@/api/admin/schedulableTimers', () => ({ schedulableTimersAPI: api }))
vi.mock('@/stores/app', () => ({ useAppStore: () => toast }))
vi.mock('vue-i18n', () => ({ useI18n: () => ({ t: (key: string) => key }) }))
vi.mock('@/components/common/BaseDialog.vue', () => ({ default: { props: ['show'], template: '<div v-if="show"><slot /></div>' } }))
vi.mock('@/components/common/Select.vue', () => ({ default: SelectStub }))
const mountTimer = (props: { accountId: number; refreshKey?: number; batchMode?: boolean; summary?: any }) => mount(SchedulableTimerControl, { props })
// The one-shot action is a USelect (options teleport only when open): pick through its model.
async function selectAction(wrapper: VueWrapper, value: 'open' | 'close') {
  wrapper.getComponent(USelect).vm.$emit('update:modelValue', value)
  await flushPromises()
}
function selectValue(wrapper: VueWrapper, testId: string, value: string | boolean) {
  const select = wrapper.findAllComponents(SelectStub).find(component => component.attributes('data-test') === testId)
  if (!select) throw new Error(`Select ${testId} not found`)
  select.vm.$emit('update:modelValue', value)
}
const task = { account_id: 7, action: 'open', version: 3, execute_at: '2026-10-23T00:00:00Z', timezone: 'Asia/Shanghai', requested_by: 9, status: 'pending', attempts: 0, actual_at: null, reason: '' }
const snapshot = () => ({ tasks: [], history: [], server_now: '2026-10-22T00:00:00Z', poll_seconds: 30, open_grace_seconds: 900, max_delay_minutes: 527040 })
let wrapper: VueWrapper
beforeEach(() => {
  vi.clearAllMocks()
  api.list.mockResolvedValue(snapshot())
  api.preview.mockResolvedValue({ execute_at: task.execute_at, timezone: 'Asia/Shanghai', local_date: '2026-10-23', local_time: '08:00', offset: '+08:00', server_now: '2026-10-22T00:00:00Z' })
  api.save.mockResolvedValue(task)
  api.cancel.mockResolvedValue(undefined)
})
afterEach(() => wrapper?.unmount())
describe('one-shot schedulable timer', () => {
  it('expands compact controls and saves 8h using server relative input', async () => {
    wrapper = mountTimer({ accountId: 7 })
    await flushPromises()
    expect(wrapper.find('[data-test="timer-form"]').exists()).toBe(false)
    await wrapper.get('[data-test="timer-entry"]').trigger('click')
    await flushPromises()
    expect(wrapper.findComponent(SelectStub).props('modelValue')).toBe('Asia/Shanghai')
    await wrapper.get('[data-test="timer-preview"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-test="timer-save"]').trigger('click')
    await flushPromises()
    expect(api.save).toHaveBeenCalledWith(7, expect.objectContaining({ mode: 'relative', hours: 8, minutes: 0, action: 'open', expected_version: 0 }))
    expect(toast.showSuccess).toHaveBeenCalled()
  })
  it('requires confirmation of the concrete local date, UTC offset and zone for HH:mm only', async () => {
    wrapper = mountTimer({ accountId: 7 })
    await flushPromises()
    await wrapper.get('[data-test="timer-entry"]').trigger('click')
    await flushPromises()
    await selectAction(wrapper, 'close')
    await wrapper.get('[data-test="timer-mode-absolute"]').trigger('click')
    await wrapper.get('[data-test="timer-preview"]').trigger('click')
    await flushPromises()
    expect(wrapper.text()).toContain('2026-10-23')
    expect(wrapper.text()).toContain('+08:00')
    expect(wrapper.text()).toContain('Asia/Shanghai')
    expect(wrapper.get('[data-test="timer-save"]').attributes('disabled')).toBeDefined()
    await wrapper.get('[data-test="timer-confirm"]').trigger('click')
    await wrapper.get('[data-test="timer-save"]').trigger('click')
    await flushPromises()
    expect(api.save).toHaveBeenCalledWith(7, expect.objectContaining({ action: 'close', date: '2026-10-23', confirmed_at: task.execute_at, hours: 0 }))
  })
  it('reloads saved tasks, edits by version and cancels the chosen action', async () => {
    api.list.mockResolvedValue({ ...snapshot(), tasks: [task] })
    wrapper = mountTimer({ accountId: 7 })
    await flushPromises()
    // The cell only carries the icon trigger; the plan itself lives in the dialog and in the tooltip.
    expect(wrapper.get('[data-test="timer-entry"]').attributes('title')).toContain('2026-10-23 08:00')
    expect(wrapper.get('[data-test="timer-entry"]').attributes('data-scheduled')).toBe('true')
    expect(wrapper.find('[data-test="timer-form"]').exists()).toBe(false)
    await wrapper.get('[data-test="timer-entry"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-test="timer-plan-open"]').exists()).toBe(true)
    await wrapper.get('[data-test="timer-edit-open"]').trigger('click')
    await flushPromises()
    expect(wrapper.get('[data-test="timer-mode-absolute"]').attributes('aria-selected')).toBe('true')
    await wrapper.get('[data-test="timer-preview"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-test="timer-confirm"]').trigger('click')
    await wrapper.get('[data-test="timer-save"]').trigger('click')
    await flushPromises()
    expect(api.save).toHaveBeenCalledWith(7, expect.objectContaining({ expected_version: 3 }))
    await wrapper.get('[data-test="timer-entry"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-test="timer-cancel-open"]').trigger('click')
    await flushPromises()
    expect(api.cancel).toHaveBeenCalledWith(7, 'open', 3)
  })
  it('shows translated validation errors and clears obsolete previews after editing', async () => {
    wrapper = mountTimer({ accountId: 7 })
    await flushPromises()
    await wrapper.get('[data-test="timer-entry"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-test="timer-preview"]').trigger('click')
    await flushPromises()
    selectValue(wrapper, 'timer-zone', 'Invalid/Zone')
    await flushPromises()
    expect(wrapper.find('[data-test="timer-save"]').exists()).toBe(false)
    api.preview.mockRejectedValue({ response: { data: { reason: 'TIMER_timezone' } } })
    await wrapper.get('[data-test="timer-preview"]').trigger('click')
    await flushPromises()
    expect(wrapper.text()).toContain('timer.errors.timezone')
  })
  it('refreshes after manual changes and keeps an accessible narrow-screen form', async () => {
    wrapper = mountTimer({ accountId: 7, refreshKey: 0 })
    await flushPromises()
    await wrapper.setProps({ refreshKey: 1 })
    await flushPromises()
    expect(api.list).toHaveBeenCalledTimes(2)
    await wrapper.get('[data-test="timer-entry"]').trigger('click')
    await flushPromises()
    expect(wrapper.get('[data-test="timer-entry"]').attributes('aria-expanded')).toBe('true')
    expect(wrapper.get('[data-test="timer-form"]').classes()).toContain('max-w-full')
    expect(wrapper.get('[data-test="timer-zone"]').attributes('aria-label')).toBeTruthy()
  })
  it('reports whether a pending or recurring schedule exists', async () => {
    api.list.mockResolvedValueOnce(snapshot())
    wrapper = mountTimer({ accountId: 7 })
    await flushPromises()
    expect(wrapper.emitted('schedule-state')).toEqual([[false]])

    api.list.mockResolvedValueOnce({ ...snapshot(), tasks: [task] })
    await wrapper.setProps({ refreshKey: 1 })
    await flushPromises()
    expect(wrapper.emitted('schedule-state')).toEqual([[false], [true]])
  })
  it('requests account reconciliation after a persisted execution changes the switch', async () => {
    api.list.mockResolvedValueOnce({ ...snapshot(), tasks: [task] })
    wrapper = mountTimer({ accountId: 7 })
    await flushPromises()
    api.list.mockResolvedValue({ ...snapshot(), tasks: [{ ...task, status: 'executed', actual_at: task.execute_at }] })
    await wrapper.setProps({ refreshKey: 1 })
    await flushPromises()
    expect(wrapper.emitted('executed')).toHaveLength(1)
  })

  it('refreshes the parent account row when a recurring schedule applies a new switch state', async () => {
    const recurring = { account_id: 7, version: 1, timezone: 'Asia/Shanghai', weekdays_only: false, periods: [{ start: '08:00', end: '18:00' }], requested_by: 9, enabled: true, updated_at: task.execute_at, last_applied_state: null, last_applied_at: null }
    api.list.mockResolvedValueOnce({ ...snapshot(), recurring })
    wrapper = mountTimer({ accountId: 7 })
    await flushPromises()
    expect(wrapper.emitted('executed')).toBeUndefined()
    api.list.mockResolvedValue({ ...snapshot(), recurring: { ...recurring, last_applied_state: true, last_applied_at: '2026-10-23T10:00:00Z' } })
    await wrapper.setProps({ refreshKey: 1 })
    await flushPromises()
    expect(wrapper.emitted('executed')).toHaveLength(1)
  })

  it('releases the preview busy state when the account changes mid-request', async () => {
    let resolvePreview!: (value: unknown) => void
    api.preview.mockReturnValue(new Promise(resolve => { resolvePreview = resolve }))
    wrapper = mountTimer({ accountId: 7 })
    await flushPromises()
    await wrapper.get('[data-test="timer-entry"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-test="timer-preview"]').trigger('click')
    expect(wrapper.get('[data-test="timer-preview"]').attributes('disabled')).toBeDefined()
    await wrapper.setProps({ accountId: 8 })
    await flushPromises()
    expect(wrapper.find('[data-test="timer-form"]').exists()).toBe(false)
    await wrapper.get('[data-test="timer-entry"]').trigger('click')
    await flushPromises()
    expect(wrapper.get('[data-test="timer-preview"]').attributes('disabled')).toBeUndefined()
    resolvePreview({ execute_at: task.execute_at, timezone: 'Asia/Shanghai', local_date: '2026-10-23', local_time: '08:00', offset: '+08:00', server_now: '2026-10-22T00:00:00Z' })
    await flushPromises()
    expect(wrapper.find('[data-test="timer-save"]').exists()).toBe(false)
  })

  it('previews and saves recurring windows with matching mode and action', async () => {
    api.preview.mockResolvedValue({ execute_at: task.execute_at, action: 'open', timezone: 'Asia/Shanghai', local_date: '2026-10-23', local_time: '08:00', offset: '+08:00', server_now: '2026-10-22T00:00:00Z' })
    wrapper = mountTimer({ accountId: 7 })
    await flushPromises()
    await wrapper.get('[data-test="timer-entry"]').trigger('click'); await wrapper.get('[data-test="timer-mode-recurring"]').trigger('click')
    await flushPromises()
    expect(wrapper.get('[data-test="timer-mode-recurring"]').attributes('aria-selected')).toBe('true')
    expect(wrapper.findAllComponents(SelectStub).find(component => component.attributes('data-test') === 'timer-day-mode')?.props('modelValue')).toBe(false)
    selectValue(wrapper, 'timer-day-mode', true)
    await wrapper.get('[data-test="timer-preview"]').trigger('click')
    await flushPromises()
    expect(api.preview).toHaveBeenLastCalledWith(7, expect.objectContaining({
      mode: 'recurring', weekdays_only: true,
      periods: [{ start: '08:00', end: '18:00' }], timezone: 'Asia/Shanghai'
    }))
    await wrapper.get('[data-test="timer-save"]').trigger('click')
    await flushPromises()
    expect(api.save).toHaveBeenLastCalledWith(7, expect.objectContaining({ mode: 'recurring', action: 'recurring', weekdays_only: true }))
  })

  it('rejects invalid or overlapping recurring windows before preview and permits adding/removing periods', async () => {
    wrapper = mountTimer({ accountId: 7 })
    await flushPromises()
    await wrapper.get('[data-test="timer-entry"]').trigger('click'); await wrapper.get('[data-test="timer-mode-recurring"]').trigger('click')
    await flushPromises()
    selectValue(wrapper, 'timer-zone', 'Invalid/Zone')
    await wrapper.get('[data-test="timer-preview"]').trigger('click')
    expect(wrapper.text()).toContain('timer.errors.timezone')
    expect(api.preview).not.toHaveBeenCalled()
    selectValue(wrapper, 'timer-zone', 'Asia/Shanghai')
    await wrapper.get('[data-test="timer-period-start"]').setValue('18:00')
    await wrapper.get('[data-test="timer-preview"]').trigger('click')
    expect(wrapper.text()).toContain('timer.errors.period')
    expect(api.preview).not.toHaveBeenCalled()
    await wrapper.get('[data-test="timer-period-start"]').setValue('08:00')
    await wrapper.get('[data-test="timer-add-period"]').trigger('click')
    expect(wrapper.findAll('[data-test="timer-period-start"]')).toHaveLength(2)
    await wrapper.get('[data-test="timer-preview"]').trigger('click')
    expect(wrapper.text()).toContain('timer.errors.overlap')
    expect(api.preview).not.toHaveBeenCalled()
    await wrapper.get('[data-test="timer-period-remove"]').trigger('click')
    expect(wrapper.findAll('[data-test="timer-period-start"]')).toHaveLength(1)
  })

  it('restores the selected one-shot action when switching out of recurring mode and cancels unsaved edits', async () => {
    wrapper = mountTimer({ accountId: 7 })
    await flushPromises()
    await wrapper.get('[data-test="timer-entry"]').trigger('click'); await selectAction(wrapper, 'close')
    await flushPromises()
    await wrapper.get('[data-test="timer-mode-recurring"]').trigger('click')
    expect(wrapper.get('[data-test="timer-mode-recurring"]').attributes('aria-selected')).toBe('true')
    await wrapper.get('[data-test="timer-mode-relative"]').trigger('click')
    await wrapper.get('[data-test="timer-preview"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-test="timer-save"]').trigger('click')
    await flushPromises()
    expect(api.save).toHaveBeenLastCalledWith(7, expect.objectContaining({ mode: 'relative', action: 'close' }))
    await wrapper.get('[data-test="timer-entry"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-test="timer-form-cancel"]').trigger('click')
    expect(wrapper.find('[data-test="timer-form"]').exists()).toBe(false)
  })

  it('clears the old account preview before reusing the control for another account', async () => {
    wrapper = mountTimer({ accountId: 7 })
    await flushPromises()
    await wrapper.get('[data-test="timer-entry"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-test="timer-preview"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-test="timer-save"]').exists()).toBe(true)
    await wrapper.setProps({ accountId: 8 })
    await flushPromises()
    expect(wrapper.find('[data-test="timer-save"]').exists()).toBe(false)
    expect(api.list).toHaveBeenLastCalledWith(8)
  })

  // The periods and the weekday scope of a recurring schedule live outside the drafted form,
  // so a recurring edit must leave no draft behind: restoring only its timezone would show
  // "restored" over periods that had silently gone back to the default.
  it('does not keep a draft for a recurring schedule', async () => {
    const drafts = () => Object.keys(sessionStorage).filter((key) => key.startsWith('app:dialog-draft:'))
    sessionStorage.clear()
    setDialogDraftUserIdResolver(() => 42)
    try {
      wrapper = mountTimer({ accountId: 7 })
      await flushPromises()
      await wrapper.get('[data-test="timer-entry"]').trigger('click')
      await flushPromises()
      await wrapper.get('[data-test="timer-mode-recurring"]').trigger('click')
      await flushPromises()
      await wrapper.get('[data-test="timer-period-start"]').setValue('09:30')
      await flushPromises()
      // Leave without saving, the way an outside click does.
      await wrapper.get('[data-test="timer-form-cancel"]').trigger('click')
      await flushPromises()
      await new Promise((resolve) => setTimeout(resolve, 350)) // past the autosave throttle
      expect(wrapper.find('[data-test="timer-form"]').exists()).toBe(false)
      expect(drafts()).toEqual([])
    } finally {
      setDialogDraftUserIdResolver(null)
      sessionStorage.clear()
    }
  })

  it('still keeps a draft for a one-shot timer', async () => {
    const drafts = () => Object.keys(sessionStorage).filter((key) => key.startsWith('app:dialog-draft:'))
    sessionStorage.clear()
    setDialogDraftUserIdResolver(() => 42)
    try {
      wrapper = mountTimer({ accountId: 7 })
      await flushPromises()
      await wrapper.get('[data-test="timer-entry"]').trigger('click')
      await flushPromises()
      await wrapper.get('[data-test="timer-mode-absolute"]').trigger('click')
      await flushPromises()
      // Leave the form without saving, the way an outside click on the dialog does.
      await wrapper.get('[data-test="timer-form-cancel"]').trigger('click')
      await flushPromises()
      expect(drafts()).toHaveLength(1)
      expect(JSON.parse(sessionStorage.getItem(drafts()[0])!).fields.mode).toBe('absolute')
    } finally {
      setDialogDraftUserIdResolver(null)
      sessionStorage.clear()
    }
  })

  it('renders passively from batch summary with zero mount list calls and zero intervals, then lazily loads on dialog open', async () => {
    const setIntervalSpy = vi.spyOn(globalThis, 'setInterval')
    const clearIntervalSpy = vi.spyOn(globalThis, 'clearInterval')
    const recurring = {
      account_id: 2,
      version: 1,
      timezone: 'Asia/Shanghai',
      weekdays_only: true,
      periods: [{ start: '09:00', end: '18:00' }],
      requested_by: 1,
      enabled: true,
      updated_at: '2026-10-21T00:00:00Z',
      last_applied_state: null,
      last_applied_at: null
    }
    const mountedRows: VueWrapper[] = []
    try {
      for (let i = 1; i <= 25; i++) {
        const summary = i === 1
          ? { account_id: 1, has_schedule: true, pending: [{ ...task, account_id: 1 }], recurring: null }
          : i === 2
            ? { account_id: 2, has_schedule: true, pending: [], recurring }
            : { account_id: i, has_schedule: false, pending: [], recurring: null }
        mountedRows.push(mountTimer({ accountId: i, refreshKey: 0, batchMode: true, summary }))
      }
      await flushPromises()

      expect(api.list).not.toHaveBeenCalled()
      expect(setIntervalSpy).not.toHaveBeenCalled()

      expect(mountedRows[0].get('[data-test="timer-entry"]').attributes('data-scheduled')).toBe('true')
      expect(mountedRows[0].get('[data-test="timer-entry"]').attributes('title')).toContain('2026-10-23 08:00')
      expect(mountedRows[1].get('[data-test="timer-entry"]').attributes('data-scheduled')).toBe('true')
      expect(mountedRows[1].get('[data-test="timer-entry"]').attributes('title')).toContain('09:00–18:00')
      expect(mountedRows[2].get('[data-test="timer-entry"]').attributes('data-scheduled')).toBe('false')

      // Parent refreshKey bumps in batch mode must not trigger N per-row list() calls.
      await mountedRows[0].setProps({ refreshKey: 1 })
      await flushPromises()
      expect(api.list).not.toHaveBeenCalled()

      // Opening the dialog lazily fetches the full snapshot and starts dialog timers only for that row.
      api.list.mockResolvedValueOnce({ ...snapshot(), tasks: [{ ...task, account_id: 1 }] })
      await mountedRows[0].get('[data-test="timer-entry"]').trigger('click')
      await flushPromises()
      expect(api.list).toHaveBeenCalledTimes(1)
      expect(api.list).toHaveBeenCalledWith(1)
      expect(setIntervalSpy).toHaveBeenCalledTimes(2)
      expect(mountedRows[0].find('[data-test="timer-plan-open"]').exists()).toBe(true)

      // Saving refreshes the single account and emits summary-updated + clears dialog timers on close.
      api.list.mockResolvedValueOnce({ ...snapshot(), tasks: [{ ...task, account_id: 1, version: 4 }] })
      await mountedRows[0].get('[data-test="timer-edit-open"]').trigger('click')
      await flushPromises()
      await mountedRows[0].get('[data-test="timer-preview"]').trigger('click')
      await flushPromises()
      await mountedRows[0].get('[data-test="timer-confirm"]').trigger('click')
      api.list.mockResolvedValueOnce({ ...snapshot(), tasks: [{ ...task, account_id: 1, version: 4 }] })
      await mountedRows[0].get('[data-test="timer-save"]').trigger('click')
      await flushPromises()
      expect(mountedRows[0].emitted('summary-updated')?.at(-1)?.[0]).toMatchObject({
        account_id: 1,
        has_schedule: true
      })
      expect(clearIntervalSpy).toHaveBeenCalledTimes(2)
    } finally {
      mountedRows.forEach(row => row.unmount())
      setIntervalSpy.mockRestore()
      clearIntervalSpy.mockRestore()
    }
  })

  it('invalidates an in-flight lazy list() and clears loading when refreshKey bumps in batch mode', async () => {
    let resolveList!: (value: unknown) => void
    api.list.mockReturnValueOnce(new Promise(resolve => { resolveList = resolve }))
    wrapper = mountTimer({
      accountId: 7,
      refreshKey: 0,
      batchMode: true,
      summary: { account_id: 7, has_schedule: false, pending: [], recurring: null }
    })
    await flushPromises()

    await wrapper.get('[data-test="timer-entry"]').trigger('click')
    expect(api.list).toHaveBeenCalledTimes(1)
    expect(wrapper.get('[data-test="timer-entry"]').attributes('disabled')).toBeDefined()

    // Parent toggles schedulable and increments refreshKey before list() settles.
    await wrapper.setProps({ refreshKey: 1 })
    await flushPromises()
    expect(api.list).toHaveBeenCalledTimes(1)
    expect(wrapper.get('[data-test="timer-entry"]').attributes('disabled')).toBeUndefined()

    // Stale response arriving later must be discarded.
    resolveList({ ...snapshot(), tasks: [task] })
    await flushPromises()
    expect(wrapper.emitted('summary-updated')).toBeUndefined()
    expect(wrapper.emitted('schedule-state')).toBeUndefined()
    expect(wrapper.get('[data-test="timer-entry"]').attributes('data-scheduled')).toBe('false')
  })

})
