import { describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import UsageExportTasksModal from '../UsageExportTasksModal.vue'
import type { UsageExportJob } from '@/api/usage'

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string, params?: Record<string, unknown>) =>
        params ? `${key}:${JSON.stringify(params)}` : key
    })
  }
})

const sampleJobs: UsageExportJob[] = [
  {
    id: 11,
    scope: 'user',
    actor_user_id: 1,
    format: 'xlsx',
    locale: 'zh',
    status: 'running',
    total_rows: 0,
    processed_rows: 4200,
    truncated: false,
    file_name: 'usage_2026-12-01_to_2026-12-11.xlsx',
    content_type: 'application/vnd.openxmlformats-officedocument.spreadsheetml.sheet',
    file_size_bytes: 0,
    created_at: '2026-12-11T09:00:00Z',
    updated_at: '2026-12-11T09:00:05Z'
  },
  {
    id: 10,
    scope: 'user',
    actor_user_id: 1,
    format: 'csv',
    locale: 'zh',
    status: 'completed',
    total_rows: 8500,
    processed_rows: 8500,
    truncated: true,
    file_name: 'usage_2026-12-01_to_2026-12-10.csv',
    content_type: 'text/csv; charset=utf-8',
    file_size_bytes: 1572864,
    expires_at: '2026-12-12T08:00:00Z',
    created_at: '2026-12-11T08:00:00Z',
    updated_at: '2026-12-11T08:00:10Z'
  }
]

const globalStubs = {
  BaseDialog: {
    props: ['show', 'title'],
    template: '<div v-if="show"><slot /><slot name="footer" /></div>'
  },
  UBadge: {
    props: ['label'],
    template: '<span>{{ label }}<slot /></span>'
  },
  UButton: {
    props: ['label', 'loading'],
    emits: ['click'],
    template: '<button type="button" @click="$emit(\'click\')">{{ label }}<slot /></button>'
  },
  UIcon: true
}

describe('UsageExportTasksModal', () => {
  it('renders empty state when there are no jobs', () => {
    const wrapper = mount(UsageExportTasksModal, {
      props: { show: true, jobs: [], loading: false },
      global: { stubs: globalStubs }
    })
    expect(wrapper.find('[data-testid="usage-export-tasks-empty"]').exists()).toBe(true)
  })

  it('renders active and completed jobs and emits cancel and download actions', async () => {
    const wrapper = mount(UsageExportTasksModal, {
      props: { show: true, jobs: sampleJobs, loading: false },
      global: { stubs: globalStubs }
    })

    expect(wrapper.text()).toContain('usage_2026-12-01_to_2026-12-11.xlsx')
    expect(wrapper.text()).toContain('usage_2026-12-01_to_2026-12-10.csv')
    expect(wrapper.text()).toContain('usage.exportTasks.truncatedBadge')
    expect(wrapper.text()).toContain('1.50 MB')

    await wrapper.get('[data-testid="usage-export-task-cancel-11"]').trigger('click')
    expect(wrapper.emitted('cancel')?.[0]?.[0]).toEqual(sampleJobs[0])

    await wrapper.get('[data-testid="usage-export-task-download-10"]').trigger('click')
    expect(wrapper.emitted('download')?.[0]?.[0]).toEqual(sampleJobs[1])
  })
})
