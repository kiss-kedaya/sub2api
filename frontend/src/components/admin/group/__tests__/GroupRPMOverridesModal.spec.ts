import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'

import type { AdminGroup } from '@/types'
import GroupRPMOverridesModal from '../GroupRPMOverridesModal.vue'

const {
  getGroupRPMOverrides,
  batchSetGroupRPMOverrides,
  clearGroupRPMOverrides,
  listUsers,
  showSuccess,
  showError,
  translate
} = vi.hoisted(() => ({
  getGroupRPMOverrides: vi.fn(),
  batchSetGroupRPMOverrides: vi.fn(),
  clearGroupRPMOverrides: vi.fn(),
  listUsers: vi.fn(),
  showSuccess: vi.fn(),
  showError: vi.fn(),
  translate: vi.fn((key: string) => key)
}))

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({ showSuccess, showError })
}))

vi.mock('@/api/admin', () => ({
  adminAPI: {
    groups: {
      getGroupRPMOverrides,
      batchSetGroupRPMOverrides,
      clearGroupRPMOverrides
    },
    users: {
      list: listUsers
    }
  }
}))

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({ t: translate })
  }
})

const group = (id = 7) => ({
  id,
  name: `Test Group ${id}`,
  platform: 'openai',
  rpm_limit: 60
}) as unknown as AdminGroup

const entry = (userId: number, rpmOverride: number) => ({
  user_id: userId,
  user_name: `user${userId}`,
  user_email: `user${userId}@example.com`,
  user_notes: '',
  user_status: 'active',
  rpm_override: rpmOverride
})

const deferred = <T>() => {
  let resolve!: (value: T) => void
  let reject!: (reason?: unknown) => void
  const promise = new Promise<T>((res, rej) => {
    resolve = res
    reject = rej
  })
  return { promise, resolve, reject }
}

function mountModal(props: { show?: boolean; group?: AdminGroup } = {}) {
  return mount(GroupRPMOverridesModal, {
    props: { show: props.show ?? false, group: props.group ?? group() },
    global: {
      stubs: {
        BaseDialog: {
          props: ['show'],
          emits: ['close'],
          template: '<div><slot /><slot name="footer" /></div>'
        },
        Tooltip: { template: '<span><slot /></span>' },
        Pagination: { template: '<div data-testid="pagination" />' },
        PlatformIcon: true
      }
    }
  })
}

async function openModal(wrapper: VueWrapper) {
  await wrapper.setProps({ show: true })
  await flushPromises()
}

const buttonByText = (wrapper: VueWrapper, text: string) =>
  wrapper.findAll('button').find((button) => button.text() === text)

describe('GroupRPMOverridesModal', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    getGroupRPMOverrides.mockReset()
    batchSetGroupRPMOverrides.mockReset()
    clearGroupRPMOverrides.mockReset()
    listUsers.mockReset()
    showSuccess.mockReset()
    showError.mockReset()
    translate.mockClear()

    getGroupRPMOverrides.mockResolvedValue([entry(1, 100), entry(2, 200)])
    batchSetGroupRPMOverrides.mockResolvedValue({ message: 'ok' })
    clearGroupRPMOverrides.mockResolvedValue({ message: 'ok' })
    listUsers.mockResolvedValue({ items: [] })
  })

  afterEach(() => {
    vi.useRealTimers()
  })

  it('clearAll only clears local entries, revert restores them, and save commits empty array', async () => {
    const wrapper = mountModal()
    await openModal(wrapper)

    expect(wrapper.text()).toContain('admin.groups.rpmOverrides (2)')

    const clearBtn = buttonByText(wrapper, 'admin.groups.clearAll')
    expect(clearBtn).toBeTruthy()
    await clearBtn!.trigger('click')
    await flushPromises()

    expect(clearGroupRPMOverrides).not.toHaveBeenCalled()
    expect(wrapper.text()).toContain('admin.groups.rpmOverrides (0)')

    const revertBtn = buttonByText(wrapper, 'admin.groups.revertChanges')
    expect(revertBtn).toBeTruthy()
    await revertBtn!.trigger('click')
    await flushPromises()
    expect(wrapper.text()).toContain('admin.groups.rpmOverrides (2)')

    await buttonByText(wrapper, 'admin.groups.clearAll')!.trigger('click')
    await flushPromises()
    await buttonByText(wrapper, 'common.save')!.trigger('click')
    await flushPromises()

    expect(clearGroupRPMOverrides).not.toHaveBeenCalled()
    expect(batchSetGroupRPMOverrides).toHaveBeenCalledTimes(1)
    expect(batchSetGroupRPMOverrides).toHaveBeenCalledWith(7, [])
  })

  it('ignores stale loadEntries resolution and error after close or unmount', async () => {
    const first = deferred<ReturnType<typeof entry>[]>()
    const second = deferred<ReturnType<typeof entry>[]>()
    getGroupRPMOverrides
      .mockReturnValueOnce(first.promise)
      .mockReturnValueOnce(second.promise)

    const wrapper = mountModal()
    await wrapper.setProps({ show: true })
    await wrapper.setProps({ group: group(8), show: false })
    await wrapper.setProps({ show: true })

    first.reject(new Error('stale error'))
    await flushPromises()
    expect(showError).not.toHaveBeenCalled()
    expect(wrapper.find('.animate-spin').exists()).toBe(true)

    second.resolve([entry(9, 55)])
    await flushPromises()
    expect(wrapper.text()).toContain('admin.groups.rpmOverrides (1)')
    expect(wrapper.text()).toContain('user9@example.com')

    const third = deferred<ReturnType<typeof entry>[]>()
    getGroupRPMOverrides.mockReturnValueOnce(third.promise)
    await wrapper.setProps({ show: false })
    await wrapper.setProps({ show: true })
    wrapper.unmount()

    third.reject(new Error('after unmount'))
    await flushPromises()
    expect(showError).not.toHaveBeenCalled()
  })

  it('ignores stale user search responses after selectUser, close, or empty query', async () => {
    const firstSearch = deferred<{ items: Array<{ id: number; email: string; username: string }> }>()
    listUsers.mockReturnValueOnce(firstSearch.promise)

    const wrapper = mountModal()
    await openModal(wrapper)

    const vm = wrapper.vm as unknown as {
      searchQuery: string
      handleSearchUsers: () => void
      selectUser: (user: { id: number; email: string; username: string }) => void
      showDropdown: boolean
      searchResults: unknown[]
      handleClose: () => void
    }

    vm.searchQuery = 'alice'
    vm.handleSearchUsers()
    vi.advanceTimersByTime(300)
    await flushPromises()
    expect(listUsers).toHaveBeenCalledTimes(1)

    vm.selectUser({ id: 42, email: 'picked@example.com', username: 'picked' })
    firstSearch.resolve({ items: [{ id: 1, email: 'alice@example.com', username: 'alice' }] })
    await flushPromises()

    expect(vm.showDropdown).toBe(false)
    expect(vm.searchResults).toEqual([])

    const secondSearch = deferred<{ items: Array<{ id: number; email: string; username: string }> }>()
    listUsers.mockReturnValueOnce(secondSearch.promise)
    vm.searchQuery = 'bob'
    vm.handleSearchUsers()
    vi.advanceTimersByTime(300)
    await flushPromises()

    vm.handleClose()
    secondSearch.resolve({ items: [{ id: 2, email: 'bob@example.com', username: 'bob' }] })
    await flushPromises()

    expect(vm.showDropdown).toBe(false)
    expect(vm.searchResults).toEqual([])
  })
})
