import { beforeEach, describe, expect, it, vi } from 'vitest'
import { defineComponent } from 'vue'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import GroupCapacityBadge from '../GroupCapacityBadge.vue'

const getGroupLoad = vi.fn()
vi.mock('@/api/admin/groups', () => ({
  groupsAPI: { getLoad: (...args: unknown[]) => getGroupLoad(...args) },
}))
vi.mock('vue-i18n', () => ({
  useI18n: () => ({ t: (key: string, params?: Record<string, unknown>) => params ? `${key}:${JSON.stringify(params)}` : key }),
}))

const PopoverStub = defineComponent({
  name: 'UPopoverStub',
  props: { open: { type: Boolean, default: false } },
  emits: ['update:open'],
  template: '<div><slot /><slot name="content" /></div>',
})

const meters = (wrapper: VueWrapper) =>
  wrapper.findAll('[data-tone]').map((meter) => ({
    tone: meter.attributes('data-tone'),
    label: meter.attributes('aria-label'),
    text: meter.text().replace(/\s+/g, ' ').trim(),
  }))

describe('GroupCapacityBadge', () => {
  it('always shows concurrency and the active-user count, and adds a sessions row when tracked', () => {
    const withoutSessions = mount(GroupCapacityBadge, {
      props: { concurrencyUsed: 4, concurrencyMax: 24, sessionsUsed: 0, sessionsMax: 0, rpmUsed: 0, rpmMax: 0 },
    })
    expect(meters(withoutSessions)).toHaveLength(2)
    expect(meters(withoutSessions)[0].text).toContain('4')
    expect(meters(withoutSessions)[0].text).toContain('24')
    expect(meters(withoutSessions)[1].text).toContain('—')

    const withSessions = mount(GroupCapacityBadge, {
      props: { concurrencyUsed: 4, concurrencyMax: 24, sessionsUsed: 9, sessionsMax: 60, rpmUsed: 42, rpmMax: 180 },
    })
    expect(meters(withSessions)).toHaveLength(4)
    expect(meters(withSessions)[2].text).toContain('9')
    expect(meters(withSessions)[2].text).toContain('60')
  })

  it('renders a real active-user count without a denominator', () => {
    const wrapper = mount(GroupCapacityBadge, {
      props: {
        concurrencyUsed: 4,
        concurrencyMax: 24,
        sessionsUsed: 0,
        sessionsMax: 0,
        rpmUsed: 0,
        rpmMax: 0,
        activeUsers: 12,
        activeUsersKnown: true,
        activeUsersWindowSeconds: 300,
      },
    })

    const active = meters(wrapper)[1]
    expect(active.text).toBe('12')
    expect(active.label).toContain('admin.groups.capacityHints.activeUsers')
    expect(active.label).toContain('"minutes":5')
  })

  it('explains each number instead of showing a bare badge', () => {
    const wrapper = mount(GroupCapacityBadge, {
      props: { concurrencyUsed: 4, concurrencyMax: 24, sessionsUsed: 9, sessionsMax: 60, rpmUsed: 42, rpmMax: 180 },
    })

    const labels = meters(wrapper).map((meter) => meter.label)
    expect(labels).toEqual([
      'admin.groups.capacityLabels.concurrency · admin.groups.capacityHints.concurrency',
      'admin.groups.capacityLabels.activeUsers · admin.groups.capacityHints.activeUsers:{"minutes":5}',
      'admin.groups.capacityLabels.sessions · admin.groups.capacityHints.sessions',
      'admin.groups.capacityLabels.rpm · admin.groups.capacityHints.rpm',
    ])
    expect(wrapper.findAll('[data-tone][tabindex="0"]')).toHaveLength(4)
  })

  it('renders unknown counters as dashes and says so in the hint', () => {
    const wrapper = mount(GroupCapacityBadge, {
      props: {
        concurrencyUsed: 0,
        concurrencyMax: 24,
        sessionsUsed: 0,
        sessionsMax: 60,
        rpmUsed: 0,
        rpmMax: 0,
        runtimeKnown: false,
      },
    })

    const rows = meters(wrapper)
    expect(rows).toHaveLength(3)
    for (const row of rows) {
      expect(row.text).toContain('—')
      expect(row.tone).toBe('unknown')
      if (!row.label.includes('activeUsers')) {
        expect(row.label).toContain('admin.groups.capacityHints.unknown')
      }
    }
  })

  it('marks a saturated group with the error tone', () => {
    const wrapper = mount(GroupCapacityBadge, {
      props: { concurrencyUsed: 24, concurrencyMax: 24, sessionsUsed: 0, sessionsMax: 0, rpmUsed: 0, rpmMax: 0 },
    })

    expect(meters(wrapper)[0].tone).toBe('full')
  })

  describe('live top-5 users hover popover', () => {
    beforeEach(() => {
      getGroupLoad.mockReset()
    })

    const mountWithPopover = (groupId = 12) => mount(GroupCapacityBadge, {
      props: {
        groupId,
        concurrencyUsed: 227,
        concurrencyMax: 20000,
        sessionsUsed: 0,
        sessionsMax: 0,
        rpmUsed: 0,
        rpmMax: 0,
        activeUsers: 127,
        activeUsersKnown: true,
      },
      global: { stubs: { teleport: true } },
    })

    it('suppresses native title tooltip on concurrency badge and does not fetch until hover opens', async () => {
      const wrapper = mountWithPopover(12)
      await flushPromises()
      expect(getGroupLoad).not.toHaveBeenCalled()
      const concurrencyBadge = wrapper.findAll('[data-tone]')[0]
      expect(concurrencyBadge.attributes('title')).toBeUndefined()
      expect(concurrencyBadge.attributes('aria-label')).toContain('admin.groups.capacityHints.concurrency')
    })

    it('loads top 5 users on hover and displays counts, sublines, and total hint', async () => {
      getGroupLoad.mockResolvedValue({
        group_id: 12,
        total_inflight: 227,
        active_user_count: 42,
        top_users: [
          { user_id: 101, email: 'alice@example.com', inflight: 68, models: ['claude-opus-4-6', 'claude-sonnet-4-6'] },
          { user_id: 102, email: 'bob@example.com', inflight: 41, models: ['gpt-5'] },
          { user_id: 103, email: 'carol@example.com', inflight: 25, models: ['gpt-5-mini'] },
          { user_id: 104, inflight: 14, models: ['claude-haiku-4-5'] },
          { user_id: 105, email: 'erin@example.com', inflight: 9 },
        ],
      })

      const wrapper = mountWithPopover(12)
      ;(wrapper.vm as unknown as { open: boolean }).open = true
      await wrapper.vm.$nextTick()
      await flushPromises()

      expect(getGroupLoad).toHaveBeenCalledTimes(1)
      expect(getGroupLoad).toHaveBeenCalledWith(12)

      const panel = wrapper.get('[data-test="group-live-load"]')
      expect(panel.text()).toContain('227 / 20000')
      expect(wrapper.get('[data-test="group-live-load-user-101"]').text()).toContain('alice@example.com')
      expect(wrapper.get('[data-test="group-live-load-user-101"]').text()).toContain('68')
      expect(wrapper.get('[data-test="group-live-load-user-101"]').text()).toContain('#101 · claude-opus-4-6 · claude-sonnet-4-6')
      expect(wrapper.get('[data-test="group-live-load-user-104"]').text()).toContain('#104')
      expect(wrapper.get('[data-test="group-live-load-user-104"]').text()).toContain('claude-haiku-4-5')
      expect(panel.text()).toContain('admin.groups.liveLoad.hintWithTotal')
      expect(panel.text()).toContain('"users":42')

      // Re-opening within 15s reuses cache without hitting API again.
      ;(wrapper.vm as unknown as { open: boolean }).open = false
      await wrapper.vm.$nextTick()
      ;(wrapper.vm as unknown as { open: boolean }).open = true
      await wrapper.vm.$nextTick()
      await flushPromises()
      expect(getGroupLoad).toHaveBeenCalledTimes(1)
    })

    it('renders empty and error states cleanly', async () => {
      getGroupLoad.mockResolvedValueOnce({
        group_id: 13,
        total_inflight: 0,
        active_user_count: 0,
        top_users: [],
      })
      const emptyWrapper = mountWithPopover(13)
      ;(emptyWrapper.vm as unknown as { open: boolean }).open = true
      await emptyWrapper.vm.$nextTick()
      await flushPromises()
      expect(emptyWrapper.find('[data-test="group-live-load-empty"]').exists()).toBe(true)

      getGroupLoad.mockRejectedValueOnce(new Error('network'))
      const errWrapper = mountWithPopover(14)
      ;(errWrapper.vm as unknown as { open: boolean }).open = true
      await errWrapper.vm.$nextTick()
      await flushPromises()
      expect(errWrapper.find('[data-test="group-live-load-error"]').exists()).toBe(true)
    })
  })
})
