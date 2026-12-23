import { flushPromises, mount } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import LoginView from '@/views/auth/LoginView.vue'

const {
  getPublicSettingsMock,
  pushMock,
  showWarningMock,
  buildOAuthLoginStartURLMock,
  startOAuthLoginMock,
  currentRouteQuery
} = vi.hoisted(() => ({
  getPublicSettingsMock: vi.fn(),
  pushMock: vi.fn(),
  showWarningMock: vi.fn(),
  buildOAuthLoginStartURLMock: vi.fn(),
  startOAuthLoginMock: vi.fn(),
  currentRouteQuery: { value: {} as Record<string, string> }
}))

const publicSettings = {
  registration_enabled: true,
  turnstile_enabled: false,
  turnstile_site_key: '',
  tencent_captcha_enabled: false,
  tencent_captcha_app_id: '',
  aliyun_captcha_enabled: false,
  aliyun_captcha_scene_id: '',
  aliyun_captcha_prefix: '',
  linuxdo_oauth_enabled: false,
  dingtalk_oauth_enabled: false,
  wechat_oauth_enabled: false,
  backend_mode_enabled: false,
  oidc_oauth_enabled: false,
  oidc_oauth_provider_name: 'OIDC',
  github_oauth_enabled: false,
  google_oauth_enabled: false,
  password_reset_enabled: false,
  passkey_enabled: false,
  login_agreement_enabled: false,
  login_agreement_documents: []
}

vi.mock('vue-router', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-router')>()
  return {
    ...actual,
    useRoute: () => ({ query: currentRouteQuery.value }),
    useRouter: () => ({
      push: pushMock,
      currentRoute: { value: { query: currentRouteQuery.value } }
    })
  }
})

vi.mock('vue-i18n', () => ({
  createI18n: () => ({
    global: {
      t: (key: string) => key
    }
  }),
  useI18n: () => ({
    t: (key: string) => key
  })
}))

vi.mock('@/stores', () => ({
  useAuthStore: () => ({
    login: vi.fn(),
    loginWithPasskey: vi.fn(),
    login2FA: vi.fn()
  }),
  useAppStore: () => ({
    showError: vi.fn(),
    showSuccess: vi.fn(),
    showWarning: showWarningMock
  })
}))

vi.mock('@/api/auth', () => ({
  buildOAuthLoginStartURL: (...args: unknown[]) => buildOAuthLoginStartURLMock(...args),
  getPublicSettings: (...args: unknown[]) => getPublicSettingsMock(...args),
  isTotp2FARequired: vi.fn(() => false),
  isWeChatWebOAuthEnabled: vi.fn(() => false),
  startOAuthLogin: (...args: unknown[]) => startOAuthLoginMock(...args)
}))

function mountLogin() {
  return mount(LoginView, {
    global: {
      stubs: {
        AuthLayout: { template: '<div><slot /><slot name="footer" /></div>' },
        DingTalkOAuthSection: true,
        EmailOAuthButtons: {
          name: 'EmailOAuthButtons',
          props: ['disabled', 'githubEnabled', 'googleEnabled'],
          emits: ['start'],
          template: '<button type="button" data-testid="oauth-stub-btn" @click="$emit(\'start\', { provider: \'github\' })">OAuth</button>'
        },
        Icon: true,
        LinuxDoOAuthSection: true,
        LoginAgreementPrompt: {
          name: 'LoginAgreementPrompt',
          props: ['visible', 'accepted', 'mode'],
          template: '<div data-testid="agreement-prompt" :data-visible="String(Boolean(visible))" />'
        },
        OidcOAuthSection: true,
        RouterLink: { props: ['to'], template: '<a :data-to="JSON.stringify(to)"><slot /></a>' },
        TotpFactorPane: true,
        TurnstileWidget: {
          name: 'TurnstileWidget',
          emits: ['verify', 'expire', 'error'],
          template: '<div data-testid="turnstile-stub" />'
        },
        WechatOAuthSection: true,
        transition: false
      }
    }
  })
}

describe('LoginView registration entry', () => {
  beforeEach(() => {
    getPublicSettingsMock.mockReset()
    pushMock.mockReset()
    showWarningMock.mockReset()
    buildOAuthLoginStartURLMock.mockReset()
    startOAuthLoginMock.mockReset()
    currentRouteQuery.value = {}
    getPublicSettingsMock.mockResolvedValue(publicSettings)
  })

  it('preserves safe redirect query when linking to /register and drops unsafe redirects', async () => {
    currentRouteQuery.value = { redirect: '/docs?page=agent-setup&agent=opencode' }
    const wrapper = mountLogin()
    await flushPromises()
    expect(wrapper.get('a[data-to]').attributes('data-to')).toBe(
      JSON.stringify({ path: '/register', query: { redirect: '/docs?page=agent-setup&agent=opencode' } })
    )
    wrapper.unmount()

    currentRouteQuery.value = { redirect: '//evil.example/phish' }
    const unsafeWrapper = mountLogin()
    await flushPromises()
    expect(unsafeWrapper.get('a[data-to]').attributes('data-to')).toBe(JSON.stringify('/register'))
    unsafeWrapper.unmount()
  })

  it('shows the registration entry when registration is enabled', async () => {
    const wrapper = mountLogin()
    await flushPromises()

    expect(wrapper.text()).toContain('auth.signUp')
  })

  it('hides the registration entry when registration is disabled', async () => {
    getPublicSettingsMock.mockResolvedValueOnce({
      ...publicSettings,
      registration_enabled: false
    })

    const wrapper = mountLogin()
    await flushPromises()

    expect(wrapper.text()).not.toContain('auth.signUp')
  })
})

describe('LoginView autofill contract', () => {
  it('marks the login form as a standard credential form', async () => {
    const wrapper = mountLogin()
    await flushPromises()

    const form = wrapper.get('form')
    expect(form.attributes('autocomplete')).toBe('on')

    const email = wrapper.get('#email')
    expect(email.attributes('name')).toBe('email')
    // 密码管理器以 username 语义识别账号字段，避免自动填充串到其它输入框。
    expect(email.attributes('autocomplete')).toBe('username')

    const password = wrapper.get('#password')
    expect(password.attributes('name')).toBe('password')
    expect(password.attributes('autocomplete')).toBe('current-password')
  })

  it('renders inline email, password, and turnstile validation errors and clears them on input', async () => {
    getPublicSettingsMock.mockResolvedValueOnce({
      ...publicSettings,
      turnstile_enabled: true,
      turnstile_site_key: 'site-key'
    })
    const wrapper = mountLogin()
    await flushPromises()

    await wrapper.get('form').trigger('submit')
    await flushPromises()

    expect(wrapper.get('[data-testid="login-email-error"]').text()).toContain('auth.emailRequired')
    expect(wrapper.get('[data-testid="login-password-error"]').text()).toContain('auth.passwordRequired')
    expect(wrapper.get('[data-testid="login-turnstile-error"]').text()).toContain('auth.completeVerification')

    await wrapper.get('#email').setValue('user@example.com')
    await wrapper.get('#password').setValue('secret')
    expect(wrapper.find('[data-testid="login-email-error"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="login-password-error"]').exists()).toBe(false)

    wrapper.findComponent({ name: 'TurnstileWidget' }).vm.$emit('error')
    await flushPromises()
    expect(wrapper.get('[data-testid="login-turnstile-error"]').text()).toContain('auth.turnstileFailed')
    wrapper.unmount()
  })

  it('blocks handleOAuthStart behind agreementGateActive and opens the agreement modal when unaccepted', async () => {
    getPublicSettingsMock.mockResolvedValueOnce({
      ...publicSettings,
      github_oauth_enabled: true,
      login_agreement_enabled: true,
      login_agreement_mode: 'modal',
      login_agreement_documents: [{ id: 'terms', title: 'Terms', content_md: '# Terms' }]
    })
    const wrapper = mountLogin()
    await flushPromises()

    await wrapper.get('[data-testid="oauth-stub-btn"]').trigger('click')
    await flushPromises()

    expect(showWarningMock).toHaveBeenCalledWith('legal.loginAgreementPrompt.loginRequiredWarning')
    expect(wrapper.get('[data-testid="agreement-prompt"]').attributes('data-visible')).toBe('true')
    expect(buildOAuthLoginStartURLMock).not.toHaveBeenCalled()
    expect(startOAuthLoginMock).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('keeps email and password inputs enabled for autofill even when login agreement is unchecked', async () => {
    getPublicSettingsMock.mockResolvedValueOnce({
      ...publicSettings,
      login_agreement_enabled: true,
      login_agreement_mode: 'checkbox',
      login_agreement_documents: [{ id: 'terms', title: 'Terms', content_md: '# Terms' }]
    })
    const wrapper = mountLogin()
    await flushPromises()

    expect(wrapper.get('#email').attributes('disabled')).toBeUndefined()
    expect(wrapper.get('#password').attributes('disabled')).toBeUndefined()

    await wrapper.get('#email').setValue('user@example.com')
    await wrapper.get('#password').setValue('secret123')
    await wrapper.get('form').trigger('submit')
    await flushPromises()

    expect(showWarningMock).toHaveBeenCalledWith('legal.loginAgreementPrompt.loginRequiredWarning')
    expect(wrapper.get('[data-testid="login-agreement-wrap"]').classes()).toContain('ring-2')
    wrapper.unmount()
  })
})
