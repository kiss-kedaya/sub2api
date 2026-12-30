import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

const {
  getAvailableGroupsMock,
  getUserGroupRatesMock,
  getVerificationFactorsMock,
  createKeyMock,
  publicSettingsRef,
  effectivePlatformOrderRef,
  effectiveDefaultSmartRoutingRef,
} = vi.hoisted(() => ({
  getAvailableGroupsMock: vi.fn(),
  getUserGroupRatesMock: vi.fn(),
  getVerificationFactorsMock: vi.fn(),
  createKeyMock: vi.fn(),
  publicSettingsRef: { current: {} as Record<string, unknown> },
  effectivePlatformOrderRef: { current: [] as string[] },
  effectiveDefaultSmartRoutingRef: { current: false },
}))

vi.mock('vue-i18n', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-i18n')>()
  return {
    ...actual,
    useI18n: () => ({ t: (key: string) => key }),
  }
})

vi.mock('@/api', () => ({
  keysAPI: {
    getVerificationFactors: (...args: unknown[]) => getVerificationFactorsMock(...args),
    create: (...args: unknown[]) => createKeyMock(...args),
  },
  userGroupsAPI: {
    getAvailable: (...args: unknown[]) => getAvailableGroupsMock(...args),
    getUserGroupRates: (...args: unknown[]) => getUserGroupRatesMock(...args),
  },
}))

vi.mock('@/stores', () => ({
  useAppStore: () => ({
    publicSettings: publicSettingsRef.current,
    effectiveApiKeyPlatformOrder: effectivePlatformOrderRef.current,
    effectiveDefaultSmartRoutingEnabled: effectiveDefaultSmartRoutingRef.current,
    showError: vi.fn(),
    showSuccess: vi.fn(),
  }),
  useAuthStore: () => ({
    user: { id: 1, email: 'demo@example.test', has_password: true },
    accountDataEpoch: 1,
  }),
}))

vi.mock('@/stores/ephemeralKeys', () => ({
  useEphemeralKeyStore: () => ({
    remember: vi.fn(),
    markSealed: vi.fn(),
  }),
}))

import CreateApiKeyModal from '../CreateApiKeyModal.vue'

enableAutoUnmount(afterEach)

describe('CreateApiKeyModal display preferences (Items 3 & 5)', () => {
  const sampleGroups = [
    { id: 1, name: 'Claude Pro', platform: 'anthropic', rate_multiplier: 1, subscription_type: 'standard' },
    { id: 2, name: 'Qwen 官key', platform: 'openai', rate_multiplier: 1, subscription_type: 'standard' },
    { id: 3, name: '国模全家桶低缓存', platform: 'composite', rate_multiplier: 0.8, subscription_type: 'standard' },
    { id: 4, name: 'GPT-5 Codex', platform: 'openai', rate_multiplier: 1, subscription_type: 'standard' },
  ]

  beforeEach(() => {
    vi.clearAllMocks()
    publicSettingsRef.current = {}
    effectivePlatformOrderRef.current = []
    effectiveDefaultSmartRoutingRef.current = false
    getAvailableGroupsMock.mockResolvedValue(sampleGroups)
    getUserGroupRatesMock.mockResolvedValue({})
    getVerificationFactorsMock.mockResolvedValue({
      password_available: true,
      totp_enabled: false,
      passkey_count: 0,
      preferred: 'password',
      available_methods: ['password'],
      seal_available: true,
      create_verification_required: false,
    })
  })

  function mountModal() {
    return mount(CreateApiKeyModal, {
      props: { show: true },
      global: {
        stubs: {
          BaseDialog: {
            props: ['show'],
            template: '<div v-if="show"><slot /><slot name="footer" /></div>',
          },
          HelpTooltip: true,
          HintFormField: { template: '<div><slot /></div>' },
          QuietStepHead: true,
          Select: {
            props: ['modelValue', 'options'],
            template: '<div data-testid="group-select-stub" :data-value="modelValue" :data-count="options?.length" />',
          },
          Toggle: true,
          GroupBadge: true,
          GroupOptionItem: true,
          PlatformIcon: true,
          KeyFactorVerification: true,
        },
      },
    })
  }

  it('orders provider tabs by api_key_platform_order, categorizes Qwen/国模 under cn, and defaults smart routing OFF', async () => {
    effectivePlatformOrderRef.current = ['cn', 'openai', 'anthropic', 'other']
    effectiveDefaultSmartRoutingRef.current = false
    const wrapper = mountModal()
    await flushPromises()

    const radioValues = wrapper
      .findAll('input[name="docs-key-provider"]')
      .map((el) => el.attributes('value'))
    expect(radioValues).toEqual(['cn', 'openai', 'anthropic', 'other'])

    // Default smart routing is OFF -> smart-routing-editor is NOT rendered
    expect(wrapper.find('[data-test="smart-routing-editor"]').exists()).toBe(false)

    // First ordered provider ('cn') is active, containing BOTH 'Qwen 官key' (id 2) and '国模全家桶低缓存' (id 3)
    const cnRadio = wrapper.get('input[name="docs-key-provider"][value="cn"]')
    expect((cnRadio.element as HTMLInputElement).checked).toBe(true)
    const groupSelect = wrapper.get('[data-testid="create-key-group-select"]')
    expect(groupSelect.attributes('data-value')).toBe('2')
    expect(groupSelect.attributes('data-count')).toBe('2')
  })

  it('enables smart routing by default only when default_smart_routing_enabled is explicitly true', async () => {
    effectivePlatformOrderRef.current = ['openai', 'anthropic', 'cn', 'other']
    effectiveDefaultSmartRoutingRef.current = true
    const wrapper = mountModal()
    await flushPromises()

    expect(wrapper.find('[data-test="smart-routing-editor"]').exists()).toBe(true)
  })
})
