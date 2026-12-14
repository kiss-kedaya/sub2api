import { flushPromises, mount } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import ProfilePersonalApiKeyCard from '@/components/user/profile/ProfilePersonalApiKeyCard.vue'

const {
  getPersonalApiKeyMock,
  createOrRegeneratePersonalApiKeyMock,
  updatePersonalApiKeyPermissionsMock,
  deletePersonalApiKeyMock,
  getVerificationFactorsMock,
  showSuccessMock,
  showErrorMock,
  factorResetMock,
} = vi.hoisted(() => ({
  getPersonalApiKeyMock: vi.fn(),
  createOrRegeneratePersonalApiKeyMock: vi.fn(),
  updatePersonalApiKeyPermissionsMock: vi.fn(),
  deletePersonalApiKeyMock: vi.fn(),
  getVerificationFactorsMock: vi.fn(),
  showSuccessMock: vi.fn(),
  showErrorMock: vi.fn(),
  factorResetMock: vi.fn(),
}))

vi.mock('@/api', () => ({
  userAPI: {
    getPersonalApiKey: getPersonalApiKeyMock,
    createOrRegeneratePersonalApiKey: createOrRegeneratePersonalApiKeyMock,
    updatePersonalApiKeyPermissions: updatePersonalApiKeyPermissionsMock,
    deletePersonalApiKey: deletePersonalApiKeyMock,
  },
  keysAPI: {
    getVerificationFactors: getVerificationFactorsMock,
  },
}))

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({
    showSuccess: showSuccessMock,
    showError: showErrorMock,
  }),
}))

vi.mock('vue-i18n', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-i18n')>()
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string, params?: Record<string, unknown>) =>
        params ? `${key}:${JSON.stringify(params)}` : key,
    }),
  }
})

const BaseDialogStub = {
  props: ['show', 'title'],
  emits: ['close'],
  template: '<div v-if="show" class="dialog-stub"><slot name="description" /><slot /><slot name="footer" /></div>',
}

const KeyFactorVerificationStub = {
  props: ['factors'],
  methods: {
    buildVerification: () => ({ method: 'password', password: 'test-password' }),
    reset: () => factorResetMock(),
  },
  template: '<div data-test="factor-stub" />',
}

const ButtonStub = {
  props: ['disabled', 'loading', 'label'],
  emits: ['click'],
  template: '<button :disabled="disabled" @click="$emit(\'click\')"><slot>{{ label }}</slot></button>',
}

function mountCard() {
  return mount(ProfilePersonalApiKeyCard, {
    global: {
      stubs: {
        BaseDialog: BaseDialogStub,
        KeyFactorVerification: KeyFactorVerificationStub,
        UButton: ButtonStub,
        UBadge: { template: '<span class="badge"><slot /></span>' },
        UIcon: true,
      },
    },
  })
}

describe('ProfilePersonalApiKeyCard', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    getVerificationFactorsMock.mockResolvedValue({
      password_available: true,
      totp_enabled: false,
      passkey_count: 0,
      preferred: 'password',
      available_methods: ['password'],
      seal_available: true,
    })
  })

  it('renders empty state, defaults to read-only on create, reveals read-only snippet, and clears secret on close', async () => {
    vi.useFakeTimers()
    try {
      getPersonalApiKeyMock.mockResolvedValue({
        exists: false,
        allow_api_key_write: false,
        rate_limit_rpm: 240,
        write_rate_limit_rpm: 60,
      })
      const plaintext = `uak_${'ab'.repeat(32)}`
      createOrRegeneratePersonalApiKeyMock.mockResolvedValue({
        key: plaintext,
        regenerated: false,
        status: {
          exists: true,
          key_prefix: 'uak_abababab...abab',
          allow_api_key_write: false,
          created_at: '2026-11-27T08:00:00Z',
          updated_at: '2026-11-27T08:00:00Z',
          last_used_at: null,
          last_used_ip: '',
          rate_limit_rpm: 240,
          write_rate_limit_rpm: 60,
        },
      })

      const wrapper = mountCard()
      await flushPromises()

      expect(wrapper.find('[data-test="personal-api-key-empty"]').exists()).toBe(true)
      await wrapper.get('[data-test="personal-api-key-create"]').trigger('click')
      await flushPromises()

      expect(wrapper.find('[data-test="personal-api-key-verify-dialog"]').exists()).toBe(true)
      const writeCheckbox = wrapper.get('[data-test="personal-api-key-write-checkbox"]')
      expect((writeCheckbox.element as HTMLInputElement).checked).toBe(false)

      await wrapper.get('[data-test="personal-api-key-verify-confirm"]').trigger('click')
      await flushPromises()

      expect(createOrRegeneratePersonalApiKeyMock).toHaveBeenCalledWith({
        verification: {
          method: 'password',
          password: 'test-password',
        },
        allow_api_key_write: false,
      })
      const revealValue = wrapper.get('[data-test="personal-api-key-reveal-value"]')
      expect(revealValue.text()).toBe(plaintext)
      expect(revealValue.classes()).toContain('truncate')
      expect(revealValue.classes()).toContain('select-all')
      expect(revealValue.classes()).not.toContain('break-all')
      expect(wrapper.get('[data-test="personal-api-key-reveal-dialog"]').text()).toContain('/api/v1/auth/me')
      expect(wrapper.get('[data-test="personal-api-key-reveal-dialog"]').text()).not.toContain('POST ')
      expect(wrapper.get('[data-test="personal-api-key-prefix"]').text()).toBe('uak_abababab...abab')

      // Unlock close button after brief guard and close: plaintext must vanish from DOM.
      vi.advanceTimersByTime(1000)
      await flushPromises()
      await wrapper.get('[data-test="personal-api-key-reveal-done"]').trigger('click')
      await flushPromises()

      expect(wrapper.find('[data-test="personal-api-key-reveal-dialog"]').exists()).toBe(false)
      expect(wrapper.html()).not.toContain(plaintext)
    } finally {
      vi.useRealTimers()
    }
  })

  it('allows opting into API key write permission on create and shows POST /api/v1/keys example', async () => {
    getPersonalApiKeyMock.mockResolvedValue({
      exists: false,
      allow_api_key_write: false,
      rate_limit_rpm: 240,
      write_rate_limit_rpm: 60,
    })
    const plaintext = `uak_${'cd'.repeat(32)}`
    createOrRegeneratePersonalApiKeyMock.mockResolvedValue({
      key: plaintext,
      regenerated: false,
      status: {
        exists: true,
        key_prefix: 'uak_cdcdcdcd...cdcd',
        allow_api_key_write: true,
        created_at: '2026-12-02T08:00:00Z',
        updated_at: '2026-12-02T08:00:00Z',
        last_used_at: null,
        last_used_ip: '',
        rate_limit_rpm: 240,
        write_rate_limit_rpm: 60,
      },
    })

    const wrapper = mountCard()
    await flushPromises()

    await wrapper.get('[data-test="personal-api-key-create"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-test="personal-api-key-write-checkbox"]').setValue(true)
    await wrapper.get('[data-test="personal-api-key-verify-confirm"]').trigger('click')
    await flushPromises()

    expect(createOrRegeneratePersonalApiKeyMock).toHaveBeenCalledWith({
      verification: {
        method: 'password',
        password: 'test-password',
      },
      allow_api_key_write: true,
    })
    expect(wrapper.get('[data-test="personal-api-key-reveal-dialog"]').text()).toContain('/api/v1/keys')
    expect(wrapper.get('[data-test="personal-api-key-reveal-dialog"]').text()).toContain('"group_id":1')
  })

  it('toggles scope in place (enable with verification, revert without verification), matches examples to scope, and revokes on delete', async () => {
    getPersonalApiKeyMock.mockResolvedValue({
      exists: true,
      key_prefix: 'uak_12345678...90ab',
      allow_api_key_write: false,
      created_at: '2026-11-27T08:00:00Z',
      updated_at: '2026-11-27T08:00:00Z',
      last_used_at: '2026-11-27T08:15:00Z',
      last_used_ip: '203.0.113.5',
      rate_limit_rpm: 240,
      write_rate_limit_rpm: 60,
    })
    updatePersonalApiKeyPermissionsMock
      .mockResolvedValueOnce({
        exists: true,
        key_prefix: 'uak_12345678...90ab',
        allow_api_key_write: true,
        created_at: '2026-11-27T08:00:00Z',
        updated_at: '2026-12-02T10:00:00Z',
        last_used_at: '2026-11-27T08:15:00Z',
        last_used_ip: '203.0.113.5',
        rate_limit_rpm: 240,
        write_rate_limit_rpm: 60,
      })
      .mockResolvedValueOnce({
        exists: true,
        key_prefix: 'uak_12345678...90ab',
        allow_api_key_write: false,
        created_at: '2026-11-27T08:00:00Z',
        updated_at: '2026-12-02T10:01:00Z',
        last_used_at: '2026-11-27T08:15:00Z',
        last_used_ip: '203.0.113.5',
        rate_limit_rpm: 240,
        write_rate_limit_rpm: 60,
      })
    deletePersonalApiKeyMock.mockResolvedValue({
      deleted: true,
      message: 'Personal API key deleted successfully',
    })

    const wrapper = mountCard()
    await flushPromises()

    expect(wrapper.find('[data-test="personal-api-key-active"]').exists()).toBe(true)
    expect(wrapper.get('[data-test="personal-api-key-prefix"]').text()).toBe('uak_12345678...90ab')
    expect(wrapper.get('[data-test="personal-api-key-scope-badge"]').text()).toBe('profile.personalApiKey.scopeBadgeReadOnly')

    // Read-only key must NOT show POST /api/v1/keys create snippet; shows read-only hint instead.
    await wrapper.get('[data-test="personal-api-key-toggle-examples"]').trigger('click')
    expect(wrapper.find('[data-test="personal-api-key-examples"]').exists()).toBe(true)
    expect(wrapper.get('[data-test="personal-api-key-examples"]').text()).toContain('Authorization: Bearer uak_YOUR_PERSONAL_KEY')
    expect(wrapper.get('[data-test="personal-api-key-examples"]').text()).not.toContain('"group_id":1')
    expect(wrapper.find('[data-test="personal-api-key-readonly-examples-hint"]').exists()).toBe(true)

    // Enable write permission in place (requires factor verification).
    await wrapper.get('[data-test="personal-api-key-toggle-write"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-test="personal-api-key-verify-dialog"]').exists()).toBe(true)
    expect(wrapper.find('[data-test="factor-stub"]').exists()).toBe(true)
    await wrapper.get('[data-test="personal-api-key-verify-confirm"]').trigger('click')
    await flushPromises()

    expect(updatePersonalApiKeyPermissionsMock).toHaveBeenNthCalledWith(1, {
      allow_api_key_write: true,
      verification: { method: 'password', password: 'test-password' },
    })
    expect(wrapper.get('[data-test="personal-api-key-scope-badge"]').text()).toBe('profile.personalApiKey.scopeBadgeReadWrite')
    expect(wrapper.get('[data-test="personal-api-key-examples"]').text()).toContain('"group_id":1')

    await wrapper.get('[data-test="personal-api-key-mode-apikey"]').trigger('click')
    expect(wrapper.get('[data-test="personal-api-key-examples"]').text()).toContain('X-API-Key: uak_YOUR_PERSONAL_KEY')

    // Revert back to read-only (no factor verification required).
    await wrapper.get('[data-test="personal-api-key-toggle-write"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-test="factor-stub"]').exists()).toBe(false)
    await wrapper.get('[data-test="personal-api-key-verify-confirm"]').trigger('click')
    await flushPromises()

    expect(updatePersonalApiKeyPermissionsMock).toHaveBeenNthCalledWith(2, {
      allow_api_key_write: false,
    })
    expect(wrapper.get('[data-test="personal-api-key-scope-badge"]').text()).toBe('profile.personalApiKey.scopeBadgeReadOnly')

    await wrapper.get('[data-test="personal-api-key-delete"]').trigger('click')
    await wrapper.get('[data-test="personal-api-key-delete-confirm"]').trigger('click')
    await flushPromises()

    expect(deletePersonalApiKeyMock).toHaveBeenCalledTimes(1)
    expect(wrapper.find('[data-test="personal-api-key-empty"]').exists()).toBe(true)
    expect(showSuccessMock).toHaveBeenCalled()
  })

  it('resets factor verification inputs when verification fails on create', async () => {
    getPersonalApiKeyMock.mockResolvedValue({
      exists: false,
      allow_api_key_write: false,
      rate_limit_rpm: 240,
      write_rate_limit_rpm: 60,
    })
    createOrRegeneratePersonalApiKeyMock.mockRejectedValue({
      reason: 'VERIFY_PASSWORD_INVALID',
      message: 'password is incorrect',
    })

    const wrapper = mountCard()
    await flushPromises()

    await wrapper.get('[data-test="personal-api-key-create"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-test="personal-api-key-verify-confirm"]').trigger('click')
    await flushPromises()

    expect(factorResetMock).toHaveBeenCalledTimes(1)
    expect(wrapper.get('[data-test="personal-api-key-verify-error"]').text()).toBe('keys.factor.passwordInvalid')
  })

  it('opens verification dialog immediately without blocking on pending verification factors and renders AgentSetupPillButton', async () => {
    let resolveFactors!: (value: Record<string, unknown>) => void
    const pendingFactors = new Promise<Record<string, unknown>>((resolve) => {
      resolveFactors = resolve
    })
    getVerificationFactorsMock.mockReturnValue(pendingFactors)
    getPersonalApiKeyMock.mockResolvedValue({
      exists: false,
      allow_api_key_write: false,
      rate_limit_rpm: 120,
      write_rate_limit_rpm: 30,
    })

    const wrapper = mountCard()
    await flushPromises()

    // Card renders empty state and Agent setup pill immediately without waiting on verification factors.
    expect(wrapper.find('[data-test="personal-api-key-empty"]').exists()).toBe(true)
    expect(wrapper.find('[data-test="personal-api-key-agent-pill"]').exists()).toBe(true)

    // Clicking create opens the dialog synchronously with inline factor loading state.
    await wrapper.get('[data-test="personal-api-key-create"]').trigger('click')
    expect(wrapper.find('[data-test="personal-api-key-verify-dialog"]').exists()).toBe(true)
    expect(wrapper.find('[data-test="personal-api-key-factors-loading"]').exists()).toBe(true)
    expect((wrapper.get('[data-test="personal-api-key-verify-confirm"]').element as HTMLButtonElement).disabled).toBe(true)

    // Once factors resolve, inline spinner clears and factor form appears.
    resolveFactors({
      password_available: true,
      totp_enabled: false,
      passkey_count: 0,
      preferred: 'password',
      available_methods: ['password'],
      seal_available: true,
    })
    await flushPromises()

    expect(wrapper.find('[data-test="personal-api-key-factors-loading"]').exists()).toBe(false)
    expect(wrapper.find('[data-test="factor-stub"]').exists()).toBe(true)
    expect((wrapper.get('[data-test="personal-api-key-verify-confirm"]').element as HTMLButtonElement).disabled).toBe(false)
  })
})
