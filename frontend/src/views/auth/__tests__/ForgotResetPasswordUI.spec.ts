import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { flushPromises, mount } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import ForgotPasswordView from '@/views/auth/ForgotPasswordView.vue'
import ResetPasswordView from '@/views/auth/ResetPasswordView.vue'

const {
  getPublicSettingsMock,
  forgotPasswordMock,
  resetPasswordMock,
  showErrorMock,
  showSuccessMock,
  routeQuery,
} = vi.hoisted(() => ({
  getPublicSettingsMock: vi.fn(),
  forgotPasswordMock: vi.fn(),
  resetPasswordMock: vi.fn(),
  showErrorMock: vi.fn(),
  showSuccessMock: vi.fn(),
  routeQuery: { email: 'user@example.com', token: 'reset-token-123' } as Record<string, string>,
}))

vi.mock('vue-router', () => ({
  useRoute: () => ({ query: routeQuery }),
}))

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({ t: (key: string) => key }),
  }
})

vi.mock('@/stores', () => ({
  useAppStore: () => ({
    showError: showErrorMock,
    showSuccess: showSuccessMock,
  }),
}))

vi.mock('@/api/auth', () => ({
  getPublicSettings: (...args: unknown[]) => getPublicSettingsMock(...args),
  forgotPassword: (...args: unknown[]) => forgotPasswordMock(...args),
  resetPassword: (...args: unknown[]) => resetPasswordMock(...args),
}))

const stubs = {
  AuthLayout: { template: '<div class="auth-card"><slot /><slot name="footer" /></div>' },
  Icon: true,
  RouterLink: { template: '<a><slot /></a>' },
  TurnstileWidget: true,
  transition: true,
}

describe('Auth password recovery UI & icon padding regression guard', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    routeQuery.email = 'user@example.com'
    routeQuery.token = 'reset-token-123'
    getPublicSettingsMock.mockResolvedValue({
      turnstile_enabled: false,
      turnstile_site_key: '',
      tencent_captcha_enabled: false,
      aliyun_captcha_enabled: false,
    })
    forgotPasswordMock.mockResolvedValue({ message: 'ok' })
    resetPasswordMock.mockResolvedValue({ message: 'ok' })
  })

  it('prevents unlayered .auth-card .input horizontal padding from clobbering icon utilities', () => {
    const css = readFileSync(resolve(__dirname, '../../../styles/auth-quiet.css'), 'utf8')
    expect(css).toContain('padding-inline-start: var(--auth-input-ps, 0.875rem)')
    expect(css).toContain('padding-inline-end: var(--auth-input-pe, 0.875rem)')
    expect(css).toContain('.auth-card .input.pl-11')
    expect(css).toContain('.auth-card .input.pr-10')
    expect(css).toContain('.auth-card .input.pr-11')
    expect(css).not.toMatch(/\.auth-card\s+\.input\s*\{[^}]*\bpadding:\s*0\s+0\.875rem/s)
  })

  it('ForgotPasswordView shows inline validation, submits cleanly, and lets user return to edit email', async () => {
    const wrapper = mount(ForgotPasswordView, { global: { stubs } })
    await flushPromises()

    const emailInput = wrapper.get('#email')
    expect(emailInput.classes()).toContain('pl-11')

    await wrapper.get('form').trigger('submit')
    expect(wrapper.get('[data-testid="forgot-password-email-error"]').text()).toContain('auth.emailRequired')

    await emailInput.setValue('boss@example.com')
    expect(wrapper.find('[data-testid="forgot-password-email-error"]').exists()).toBe(false)

    await wrapper.get('form').trigger('submit')
    await flushPromises()

    expect(forgotPasswordMock).toHaveBeenCalledWith({
      email: 'boss@example.com',
      turnstile_token: undefined,
      tencent_captcha_ticket: undefined,
      tencent_captcha_randstr: undefined,
    })
    expect(wrapper.get('[data-testid="forgot-password-submitted-email"]').text()).toBe('boss@example.com')

    await wrapper.get('[data-testid="forgot-password-retry"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('#email').exists()).toBe(true)
  })

  it('ResetPasswordView preserves icon clearance and provides live mismatch feedback', async () => {
    const wrapper = mount(ResetPasswordView, { global: { stubs } })
    await flushPromises()

    expect(wrapper.get('#email').classes()).toContain('pl-11')
    expect(wrapper.get('#password').classes()).toContain('pl-11')
    expect(wrapper.get('#password').classes()).toContain('pr-11')
    expect(wrapper.get('#confirmPassword').classes()).toContain('pl-11')
    expect(wrapper.get('#confirmPassword').classes()).toContain('pr-11')

    await wrapper.get('#password').setValue('newpass123')
    await wrapper.get('#confirmPassword').setValue('different')
    expect(wrapper.get('[data-testid="reset-confirm-password-error"]').text()).toContain(
      'auth.passwordsDoNotMatch',
    )

    await wrapper.get('#confirmPassword').setValue('newpass123')
    expect(wrapper.find('[data-testid="reset-confirm-password-error"]').exists()).toBe(false)
  })
})
