import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import SmtpRelaysPanel, { type SmtpRelayFormItem } from '../SmtpRelaysPanel.vue'

const { testSmtpConnection, showSuccess, showError } = vi.hoisted(() => ({
  testSmtpConnection: vi.fn(),
  showSuccess: vi.fn(),
  showError: vi.fn(),
}))

vi.mock('@/api/admin', () => ({
  adminAPI: {
    settings: {
      testSmtpConnection,
    },
  },
}))

vi.mock('@/stores', () => ({
  useAppStore: () => ({
    showSuccess,
    showError,
  }),
}))

vi.mock('vue-i18n', async (original) => ({
  ...(await original<typeof import('vue-i18n')>()),
  useI18n: () => ({
    t: (key: string, params?: Record<string, unknown>) =>
      params ? `${key} ${JSON.stringify(params)}` : key,
  }),
}))

const UButtonStub = {
  props: ['disabled', 'loading', 'label'],
  emits: ['click'],
  template: '<button type="button" :disabled="disabled" @click="$emit(\'click\')"><slot>{{ label }}</slot></button>',
}

const UInputStub = {
  props: ['modelValue', 'type', 'placeholder', 'disabled'],
  emits: ['update:modelValue'],
  template: '<input :value="modelValue" :type="type || \'text\'" :placeholder="placeholder" :disabled="disabled" @input="$emit(\'update:modelValue\', $event.target.value)" />',
}

const SelectStub = {
  props: ['modelValue', 'options', 'disabled'],
  emits: ['update:modelValue'],
  template: '<select :value="modelValue" :disabled="disabled" @change="$emit(\'update:modelValue\', $event.target.value)"><option v-for="o in options" :key="o.value" :value="o.value">{{ o.label }}</option></select>',
}

function makeCloudflareRelay(overrides: Partial<SmtpRelayFormItem> = {}): SmtpRelayFormItem {
  return {
    id: 'cf-email-1',
    name: 'Cloudflare Mail',
    provider: 'cloudflare',
    account_id: '0123456789abcdef0123456789abcdef',
    enabled: true,
    priority: 0,
    weight: 1,
    host: '',
    port: 587,
    username: '',
    password: '',
    password_configured: true,
    password_dirty: false,
    saved_provider: 'cloudflare',
    saved_account_id: '0123456789abcdef0123456789abcdef',
    saved_host: '',
    saved_port: 587,
    from: 'noreply@example.test',
    from_name: 'Demo Mailer',
    use_tls: true,
    max_per_minute: 30,
    max_per_hour: 300,
    ...overrides,
  }
}

describe('SmtpRelaysPanel (Cloudflare Email Service)', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    testSmtpConnection.mockResolvedValue({ message: 'Cloudflare Email Service connection successful' })
  })

  it('adds a Cloudflare Email Service relay and expands the setup tutorial', async () => {
    const wrapper = mount(SmtpRelaysPanel, {
      props: {
        strategy: 'failover',
        relays: [],
        statuses: [],
      },
      global: {
        stubs: {
          UButton: UButtonStub,
          UInput: UInputStub,
          UBadge: { template: '<span><slot /></span>' },
          UIcon: { template: '<i />' },
          Select: SelectStub,
          Toggle: { props: ['modelValue'], template: '<input type="checkbox" :checked="modelValue" />' },
          SettingPanel: { template: '<div><slot /></div>' },
          SettingGroup: { template: '<div><slot /></div>' },
          SettingRow: { template: '<div><slot name="control" /></div>' },
          SettingsSection: { template: '<section><slot name="actions" /><slot /></section>' },
        },
      },
    })

    expect(wrapper.find('[data-testid="cloudflare-email-guide"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="cloudflare-email-guide-body"]').exists()).toBe(false)

    await wrapper.get('[data-testid="add-cloudflare-email-relay"]').trigger('click')
    await flushPromises()

    expect(wrapper.find('[data-testid="cloudflare-email-guide-body"]').exists()).toBe(true)
    // Manually collapse and verify clicking Add Cloudflare Email re-expands the guide.
    await wrapper.get('[data-testid="cloudflare-email-guide-toggle"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="cloudflare-email-guide-body"]').exists()).toBe(false)
    await wrapper.get('[data-testid="add-cloudflare-email-relay"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="cloudflare-email-guide-body"]').exists()).toBe(true)

    const emitted = wrapper.emitted('update:relays')
    expect(emitted).toBeTruthy()
    const added = emitted![0][0] as SmtpRelayFormItem[]
    expect(added).toHaveLength(1)
    expect(added[0].provider).toBe('cloudflare')
    expect(added[0].priority).toBe(0)
  })

  it('renders Cloudflare fields without Use TLS toggle and sends Cloudflare payload on test connection', async () => {
    const relay = makeCloudflareRelay()
    const wrapper = mount(SmtpRelaysPanel, {
      props: {
        strategy: 'failover',
        relays: [relay],
        statuses: [],
      },
      global: {
        stubs: {
          UButton: UButtonStub,
          UInput: UInputStub,
          UBadge: { template: '<span><slot /></span>' },
          UIcon: { template: '<i />' },
          Select: SelectStub,
          Toggle: { props: ['modelValue'], template: '<input type="checkbox" :checked="modelValue" />' },
          SettingPanel: { template: '<div><slot /></div>' },
          SettingGroup: { template: '<div><slot /></div>' },
          SettingRow: { template: '<div><slot name="control" /></div>' },
          SettingsSection: { template: '<section><slot name="actions" /><slot /></section>' },
        },
      },
    })

    expect(wrapper.text()).toContain('admin.settings.smtp.relays.cloudflareAccountId')
    expect(wrapper.text()).toContain('admin.settings.smtp.relays.cloudflareApiToken')
    expect(wrapper.text()).toContain('admin.settings.smtp.relays.statusPending')
    expect(wrapper.text()).not.toContain('admin.settings.smtp.relays.statusHealthy')
    expect(wrapper.text()).not.toContain('admin.settings.smtp.useTls')

    const testBtn = wrapper.findAll('button').find((b) => b.text().includes('admin.settings.smtp.relays.testRelay'))
    expect(testBtn).toBeTruthy()
    await testBtn!.trigger('click')
    await flushPromises()

    expect(testSmtpConnection).toHaveBeenCalledWith({
      relay_id: 'cf-email-1',
      provider: 'cloudflare',
      cloudflare_account_id: '0123456789abcdef0123456789abcdef',
      smtp_password: '',
      smtp_from_email: 'noreply@example.test',
    })
    expect(showSuccess).toHaveBeenCalledWith('Cloudflare Email Service connection successful')
  })

  it('surfaces origin-changed hint when Cloudflare Account ID changes without a new token', () => {
    const relay = makeCloudflareRelay({
      account_id: 'fedcba9876543210fedcba9876543210',
      saved_account_id: '0123456789abcdef0123456789abcdef',
      password_configured: true,
      password: '',
    })
    const wrapper = mount(SmtpRelaysPanel, {
      props: {
        strategy: 'failover',
        relays: [relay],
        statuses: [],
      },
      global: {
        stubs: {
          UButton: UButtonStub,
          UInput: UInputStub,
          UBadge: { template: '<span><slot /></span>' },
          UIcon: { template: '<i />' },
          Select: SelectStub,
          Toggle: { props: ['modelValue'], template: '<input type="checkbox" :checked="modelValue" />' },
          SettingPanel: { template: '<div><slot /></div>' },
          SettingGroup: { template: '<div><slot /></div>' },
          SettingRow: { template: '<div><slot name="control" /></div>' },
          SettingsSection: { template: '<section><slot name="actions" /><slot /></section>' },
        },
      },
    })

    expect(wrapper.text()).toContain('admin.settings.smtp.relays.cloudflareOriginChangedHint')
  })
})
