import { flushPromises, mount } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createI18n } from 'vue-i18n'
import zhSubsiteAdmin from '@/i18n/locales/zh/subsiteAdmin'
import SubsiteRedeemCodeLookupCard from '../SubsiteRedeemCodeLookupCard.vue'

const { lookupRedeemCodeMock, showErrorMock, copyToClipboardMock } = vi.hoisted(() => ({
  lookupRedeemCodeMock: vi.fn(),
  showErrorMock: vi.fn(),
  copyToClipboardMock: vi.fn(),
}))

vi.mock('@/api/subsiteAdmin', () => ({
  subsiteAdminAPI: {
    lookupRedeemCode: lookupRedeemCodeMock,
  },
}))

vi.mock('@/stores', () => ({
  useAppStore: () => ({
    showError: showErrorMock,
  }),
}))

vi.mock('@/composables/useClipboard', () => ({
  useClipboard: () => ({
    copyToClipboard: copyToClipboardMock,
  }),
}))

function mountCard() {
  const i18n = createI18n({
    legacy: false,
    locale: 'zh',
    messages: {
      zh: {
        common: {
          unknownError: '未知错误',
        },
        subsiteAdmin: zhSubsiteAdmin,
      },
    },
  })
  return mount(SubsiteRedeemCodeLookupCard, {
    global: {
      plugins: [i18n],
      stubs: {
        UIcon: { props: ['name'], template: '<span class="u-icon-stub" />' },
        UInput: {
          props: ['modelValue', 'placeholder'],
          emits: ['update:modelValue'],
          template:
            '<input :value="modelValue" :placeholder="placeholder" @input="$emit(\'update:modelValue\', $event.target.value)" />',
        },
        UButton: {
          props: ['label', 'type', 'disabled', 'loading'],
          emits: ['click'],
          template:
            '<button :type="type || \'button\'" :disabled="disabled || loading" @click="$emit(\'click\', $event)">{{ label }}</button>',
        },
        UBadge: {
          template: '<span class="u-badge-stub"><slot /></span>',
        },
        Icon: { props: ['name'], template: '<span class="icon-stub" />' },
      },
    },
  })
}

describe('SubsiteRedeemCodeLookupCard', () => {
  beforeEach(() => {
    lookupRedeemCodeMock.mockReset()
    showErrorMock.mockReset()
    copyToClipboardMock.mockReset()
  })

  it('shows inline hint and skips request on blank input', async () => {
    const wrapper = mountCard()
    await wrapper.find('form').trigger('submit')
    await flushPromises()

    expect(lookupRedeemCodeMock).not.toHaveBeenCalled()
    expect(wrapper.find('[data-testid="redeem-lookup-hint"]').exists()).toBe(true)
    expect(showErrorMock).not.toHaveBeenCalled()
  })

  it('renders used redeem code details including redeemer username, email, ID and timestamps', async () => {
    lookupRedeemCodeMock.mockResolvedValue({
      found: true,
      redeem_code: {
        id: 902,
        code: 'SUB-USED****',
        type: 'balance',
        value: 25,
        status: 'used',
        used_by: 910001,
        used_by_username: 'alice_sub',
        used_by_email: 'alice@example.test',
        used_at: '2026-12-01T10:00:00Z',
        expires_at: '2027-01-01T00:00:00Z',
        notes: 'VIP活动码',
        created_at: '2026-11-28T08:00:00Z',
      },
    })

    const wrapper = mountCard()
    await wrapper.find('[data-testid="redeem-lookup-input"]').setValue('  SUB-USED-CODE-902  ')
    await wrapper.find('form').trigger('submit')
    await flushPromises()

    expect(lookupRedeemCodeMock).toHaveBeenCalledWith('SUB-USED-CODE-902')
    const found = wrapper.find('[data-testid="redeem-lookup-result-found"]')
    expect(found.exists()).toBe(true)
    expect(wrapper.find('[data-testid="redeem-lookup-code"]').text()).toBe('SUB-USED****')
    expect(wrapper.find('[data-testid="redeem-lookup-status"]').text()).toBe('已核销')
    expect(wrapper.find('[data-testid="redeem-lookup-type"]').text()).toBe('余额兑换码')
    expect(wrapper.find('[data-testid="redeem-lookup-value"]').text()).toBe('$25.00')
    expect(wrapper.find('[data-testid="redeem-lookup-user-card"]').text()).toContain('alice_sub')
    expect(wrapper.find('[data-testid="redeem-lookup-user-card"]').text()).toContain('#910001')
    expect(wrapper.find('[data-testid="redeem-lookup-user-card"]').text()).toContain('alice@example.test')
    expect(wrapper.find('[data-testid="redeem-lookup-notes"]').text()).toContain('VIP活动码')
    expect(showErrorMock).not.toHaveBeenCalled()
  })

  it('renders neutral empty state when not found without triggering error toast', async () => {
    lookupRedeemCodeMock.mockResolvedValue({
      found: false,
      redeem_code: null,
    })

    const wrapper = mountCard()
    await wrapper.find('[data-testid="redeem-lookup-input"]').setValue('UNKNOWN-CODE-000')
    await wrapper.find('form').trigger('submit')
    await flushPromises()

    expect(wrapper.find('[data-testid="redeem-lookup-result-not-found"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="redeem-lookup-result-found"]').exists()).toBe(false)
    expect(showErrorMock).not.toHaveBeenCalled()

    await wrapper.find('[data-testid="redeem-lookup-clear"]').trigger('click')
    expect(wrapper.find('[data-testid="redeem-lookup-result-not-found"]').exists()).toBe(false)
    expect((wrapper.find('[data-testid="redeem-lookup-input"]').element as HTMLInputElement).value).toBe('')
  })

  it('clears stale lookup result on input edit and when a subsequent lookup fails', async () => {
    lookupRedeemCodeMock
      .mockResolvedValueOnce({
        found: true,
        redeem_code: {
          id: 902,
          code: 'SUB-AAA1****',
          type: 'balance',
          value: 25,
          status: 'used',
          used_by: 910001,
          used_by_username: 'alice_sub',
          used_by_email: 'alice@example.test',
          used_at: '2026-12-01T10:00:00Z',
          created_at: '2026-11-28T08:00:00Z',
        },
      })
      .mockRejectedValueOnce(new Error('network error'))

    const wrapper = mountCard()
    const input = wrapper.find('[data-testid="redeem-lookup-input"]')

    // First lookup succeeds and renders code A
    await input.setValue('SUB-AAA1-CODE')
    await wrapper.find('form').trigger('submit')
    await flushPromises()
    expect(wrapper.find('[data-testid="redeem-lookup-result-found"]').exists()).toBe(true)

    // Editing input immediately clears stale code A details
    await input.setValue('SUB-BBB2-CODE')
    expect(wrapper.find('[data-testid="redeem-lookup-result-found"]').exists()).toBe(false)

    // Subsequent failing lookup keeps result cleared and reports error
    await wrapper.find('form').trigger('submit')
    await flushPromises()
    expect(wrapper.find('[data-testid="redeem-lookup-result-found"]').exists()).toBe(false)
    expect(showErrorMock).toHaveBeenCalledTimes(1)
  })
})
