import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, shallowMount } from '@vue/test-utils'
import PaymentView from '../PaymentView.vue'
import { PAYMENT_RECOVERY_STORAGE_KEY } from '@/components/payment/paymentFlow'
import { formatPaymentAmount } from '@/components/payment/currency'
import AmountInput from '@/components/payment/AmountInput.vue'
import SubscriptionPlanCard from '@/components/payment/SubscriptionPlanCard.vue'
import ConsoleTabs from '@/components/common/ConsoleTabs.vue'
import HelpTooltip from '@/components/common/HelpTooltip.vue'
import en from '@/i18n/locales/en'
import zh from '@/i18n/locales/zh'
import type { CheckoutInfoResponse, MethodLimit, SubscriptionPlan } from '@/types/payment'

const routeState = vi.hoisted(() => ({
  path: '/purchase',
  query: {} as Record<string, unknown>,
}))

const routerReplace = vi.hoisted(() => vi.fn())
const routerPush = vi.hoisted(() => vi.fn())
const routerResolve = vi.hoisted(() => vi.fn(() => ({ href: '/payment/stripe?mock=1' })))
const createOrder = vi.hoisted(() => vi.fn())
const refreshUser = vi.hoisted(() => vi.fn())
const fetchActiveSubscriptions = vi.hoisted(() => vi.fn().mockResolvedValue(undefined))
const showError = vi.hoisted(() => vi.fn())
const showInfo = vi.hoisted(() => vi.fn())
const showWarning = vi.hoisted(() => vi.fn())
const getCheckoutInfo = vi.hoisted(() => vi.fn())
const updatePaymentConfig = vi.hoisted(() => vi.fn())
const authState = vi.hoisted(() => ({ isAdmin: false, isSubsiteUser: false }))
const bridgeInvoke = vi.hoisted(() => vi.fn())
const translate = vi.hoisted(() => vi.fn((key: string) => key))

vi.mock('vue-router', async () => {
  const actual = await vi.importActual<typeof import('vue-router')>('vue-router')
  return {
    ...actual,
    useRoute: () => routeState,
    useRouter: () => ({
      replace: routerReplace,
      push: routerPush,
      resolve: routerResolve,
    }),
  }
})

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({
      t: translate,
    }),
  }
})

vi.mock('@/stores/auth', () => ({
  useAuthStore: () => ({
    user: {
      username: 'demo-user',
      balance: 0,
    },
    refreshUser,
    get isAdmin() {
      return authState.isAdmin
    },
    get isSubsiteUser() {
      return authState.isSubsiteUser
    },
  }),
}))

vi.mock('@/api/admin/payment', () => ({
  adminPaymentAPI: {
    updateConfig: updatePaymentConfig,
  },
  default: {
    updateConfig: updatePaymentConfig,
  },
}))

vi.mock('@/stores/payment', () => ({
  usePaymentStore: () => ({
    createOrder,
  }),
}))

vi.mock('@/stores/subscriptions', () => ({
  useSubscriptionStore: () => ({
    activeSubscriptions: [],
    fetchActiveSubscriptions,
  }),
}))

vi.mock('@/stores', async () => {
  const { reactive } = await import('vue')
  return {
    useAppStore: () => reactive({
      showError,
      showInfo,
      showWarning,
      cachedPublicSettings: { custom_menu_items: [{ id: '322273f5aaa4d036', url: 'https://payment.example.test/recharge' }] },
    }),
  }
})

vi.mock('@/api/payment', () => ({
  paymentAPI: {
    getCheckoutInfo,
  },
}))

vi.mock('@/utils/device', () => ({
  isMobileDevice: () => true,
}))

// The key-rotation gate has its own spec; page specs only need a stable,
// non-required gate unless a test explicitly flips it on.
const keyRotationGateMock = vi.hoisted(() => ({ requiredRef: null as any, statusRef: null as any }))
vi.mock('@/composables/useKeyRotationGate', async () => {
  const { ref } = await import('vue')
  keyRotationGateMock.requiredRef = ref(false)
  keyRotationGateMock.statusRef = ref(null)
  return {
    useKeyRotationGate: () => ({
      required: keyRotationGateMock.requiredRef,
      status: keyRotationGateMock.statusRef,
      refresh: vi.fn(),
    }),
    resetKeyRotationGate: vi.fn(),
    markKeyRotationRequired: vi.fn(),
    ensureKeyRotationGate: vi.fn(),
  }
})
vi.mock('@/api/keyRotationGate', async () => {
  const codes = await vi.importActual<typeof import('@/api/keyRotationGateCodes')>('@/api/keyRotationGateCodes')
  return {
    ...codes,
    isKeyRotationRequiredError: codes.isKeyRotationRequiredPayload,
    keyRotationGateAPI: { getStatus: vi.fn() },
  }
})

function checkoutInfoFixture(overrides: Partial<CheckoutInfoResponse> = {}) {
  const wxpayMethod: MethodLimit = {
    daily_limit: 0,
    daily_used: 0,
    daily_remaining: 0,
    single_min: 0,
    single_max: 0,
    fee_rate: 0,
    available: true,
  }
  const data: CheckoutInfoResponse = {
    methods: {
      wxpay: wxpayMethod,
    },
    global_min: 0,
    global_max: 0,
    plans: [],
    balance_disabled: false,
    balance_recharge_multiplier: 1,
    subscription_usd_to_cny_rate: 0,
    recharge_fee_rate: 0,
    help_text: '',
    help_image_url: '',
    stripe_publishable_key: '',
  }

  return {
    data: { ...data, ...overrides },
  }
}

function checkoutInfoWithPlansFixture(options: {
  checkout?: Partial<CheckoutInfoResponse>
  method?: Partial<MethodLimit>
  plan?: Partial<SubscriptionPlan>
} = {}) {
  const base = checkoutInfoFixture(options.checkout).data
  const plan: SubscriptionPlan = {
    id: 7,
    group_id: 3,
    name: 'Starter',
    description: '',
    price: 128,
    original_price: 0,
    validity_days: 30,
    validity_unit: 'day',
    rate_multiplier: 1,
    daily_limit_usd: null,
    weekly_limit_usd: null,
    monthly_limit_usd: null,
    features: [],
    group_platform: 'openai',
    sort_order: 1,
    for_sale: true,
    group_name: 'OpenAI',
    ...options.plan,
  }

  return {
    data: {
      ...base,
      methods: {
        ...base.methods,
        wxpay: {
          ...base.methods.wxpay,
          ...options.method,
        },
      },
      plans: [plan],
    },
  }
}

function jsapiOrderFixture(resumeToken: string) {
  return {
    order_id: 123,
    amount: 88,
    pay_amount: 88,
    fee_rate: 0,
    expires_at: '2099-01-01T00:10:00.000Z',
    payment_type: 'wxpay',
    out_trade_no: 'sub2_jsapi_123',
    result_type: 'jsapi_ready' as const,
    resume_token: resumeToken,
    jsapi: {
      appId: 'wx123',
      timeStamp: '1712345678',
      nonceStr: 'nonce',
      package: 'prepay_id=wx123',
      signType: 'RSA',
      paySign: 'signed',
    },
  }
}

function oauthOrderFixture() {
  return {
    order_id: 456,
    amount: 128,
    pay_amount: 128,
    fee_rate: 0,
    expires_at: '2099-01-01T00:10:00.000Z',
    payment_type: 'wxpay',
    result_type: 'oauth_required' as const,
    oauth: {
      authorize_url: '/api/v1/auth/oauth/wechat/payment/start?payment_type=wxpay&redirect=%2Fpurchase%3Ffrom%3Dwechat',
      appid: 'wx123',
      scope: 'snsapi_base',
      redirect_url: '/auth/wechat/payment/callback',
    },
  }
}

async function mountSubscriptionConfirm(options: Parameters<typeof checkoutInfoWithPlansFixture>[0] = {}) {
  vi.useRealTimers()
  routeState.path = '/purchase'
  routeState.query = {
    tab: 'subscription',
    group: '3',
  }
  routerReplace.mockReset().mockResolvedValue(undefined)
  routerPush.mockReset().mockResolvedValue(undefined)
  routerResolve.mockClear()
  createOrder.mockReset()
  refreshUser.mockReset()
  fetchActiveSubscriptions.mockReset().mockResolvedValue(undefined)
  showError.mockReset()
  showInfo.mockReset()
  showWarning.mockReset()
  getCheckoutInfo.mockReset().mockResolvedValue(checkoutInfoWithPlansFixture(options))
  bridgeInvoke.mockReset()
  window.localStorage.clear()
  ;(window as Window & { WeixinJSBridge?: { invoke: typeof bridgeInvoke } }).WeixinJSBridge = undefined

  const wrapper = shallowMount(PaymentView, {
    global: {
      stubs: {
        AppLayout: {
          template: '<div><slot /></div>',
        },
        UButton: {
          template: '<button type="button"><slot /></button>',
        },
        Button: {
          template: '<button type="button"><slot /></button>',
        },
        BaseDialog: {
          props: ['show'],
          template: '<div v-if="show"><slot /><slot name="footer" /></div>',
        },
        Teleport: true,
        Transition: false,
      },
    },
  })
  await flushPromises()
  await flushPromises()
  return wrapper
}

async function mountSubscriptionPlanList(planCount: number) {
  vi.useRealTimers()
  routeState.path = '/purchase'
  routeState.query = { tab: 'subscription' }
  routerReplace.mockReset().mockResolvedValue(undefined)
  routerPush.mockReset().mockResolvedValue(undefined)
  routerResolve.mockClear()
  createOrder.mockReset()
  refreshUser.mockReset()
  fetchActiveSubscriptions.mockReset().mockResolvedValue(undefined)
  showError.mockReset()
  showInfo.mockReset()
  showWarning.mockReset()
  const basePlan = checkoutInfoWithPlansFixture().data.plans[0]
  const plans = Array.from({ length: planCount }, (_, index) => ({
    ...basePlan,
    id: index + 1,
    name: `Plan ${index + 1}`,
  }))
  getCheckoutInfo.mockReset().mockResolvedValue(checkoutInfoFixture({ plans }))
  bridgeInvoke.mockReset()
  window.localStorage.clear()
  ;(window as Window & { WeixinJSBridge?: { invoke: typeof bridgeInvoke } }).WeixinJSBridge = undefined

  const wrapper = shallowMount(PaymentView, {
    global: {
      stubs: {
        AppLayout: {
          template: '<div><slot /></div>',
        },
        UButton: {
          template: '<button type="button"><slot /></button>',
        },
        Button: {
          template: '<button type="button"><slot /></button>',
        },
        BaseDialog: {
          props: ['show'],
          template: '<div v-if="show"><slot /><slot name="footer" /></div>',
        },
        Teleport: true,
        Transition: false,
      },
    },
  })
  await flushPromises()
  await flushPromises()
  return wrapper
}

describe('PaymentView help text', () => {
  beforeEach(() => {
    vi.useRealTimers()
    routeState.path = '/purchase'
    routeState.query = {}
    createOrder.mockReset()
    window.localStorage.clear()
  })

  async function mountHelp(help_text: string, help_image_url = '') {
    getCheckoutInfo.mockReset().mockResolvedValue(checkoutInfoFixture({ help_text, help_image_url }))
    const wrapper = shallowMount(PaymentView, {
      global: {
        stubs: {
          AppLayout: { template: '<div><slot /></div>' },
          UButton: { template: '<button type="button"><slot /></button>' },
          Button: { template: '<button type="button"><slot /></button>' },
          BaseDialog: { props: ['show'], template: '<div v-if="show"><slot /><slot name="footer" /></div>' },
          Teleport: true,
          Transition: false,
        },
      },
    })
    await flushPromises()
    return wrapper
  }

  it('renders headings, emphasis, links, and lists in payment help without starting checkout', async () => {
    const wrapper = await mountHelp('## Recharge help\n\n**Read first**\n\n- [Contact support](https://example.com/help)')
    const help = wrapper.get('.markdown-body')
    expect(help.get('h2').text()).toBe('Recharge help')
    expect(help.get('strong').text()).toBe('Read first')
    expect(help.get('li a').attributes('href')).toBe('https://example.com/help')
    expect(createOrder).not.toHaveBeenCalled()
  })

  it('removes scripts, event handlers, and unsafe URLs from rendered help', async () => {
    const wrapper = await mountHelp([
      '<script>alert(1)</script>',
      '<img src="https://example.com/help.png" onerror="alert(1)">',
      '[Unsafe](javascript:alert%281%29)',
      '[Support](https://example.com/help)',
    ].join('\n\n'))
    const help = wrapper.get('.markdown-body')
    expect(help.find('script').exists()).toBe(false)
    expect(help.get('img').attributes('onerror')).toBeUndefined()
    expect(help.findAll('a').map(link => link.attributes('href'))).toEqual([undefined, 'https://example.com/help'])
  })

  it('keeps plain-text soft line breaks and the separate help image preview', async () => {
    const wrapper = await mountHelp('First line\nSecond line', 'https://example.com/help.png')
    const help = wrapper.get('.markdown-body')
    expect(help.get('p').text()).toBe('First line\nSecond line')
    expect(help.find('br').exists()).toBe(false)
    await wrapper.get('img').trigger('click')
    expect(wrapper.findAll('img')).toHaveLength(2)
    expect(wrapper.findAll('img')[1].attributes('src')).toBe('https://example.com/help.png')
  })

  it('keeps image-only help without an empty Markdown container', async () => {
    const wrapper = await mountHelp('', 'https://example.com/help.png')
    expect(wrapper.find('.markdown-body').exists()).toBe(false)
    expect(wrapper.get('img').attributes('src')).toBe('https://example.com/help.png')
  })
})

describe('PaymentView recharge center visibility', () => {
  const wrappers: ReturnType<typeof shallowMount>[] = []

  beforeEach(() => {
    vi.useFakeTimers()
    routeState.path = '/purchase'
    routeState.query = {}
    window.localStorage.clear()
    createOrder.mockReset()
  })

  afterEach(() => {
    wrappers.splice(0).forEach(wrapper => wrapper.unmount())
    vi.useRealTimers()
  })

  async function mountEntry(overrides: Partial<CheckoutInfoResponse> = {}) {
    const method = checkoutInfoFixture().data.methods.wxpay
    getCheckoutInfo.mockReset().mockResolvedValue(checkoutInfoFixture({
      methods: { epusdt: { ...method, currency: 'CNY' } }, ...overrides,
    }))
    const wrapper = shallowMount(PaymentView, { global: { stubs: {
      AppLayout: { template: '<div><slot /></div>' },
      UButton: { template: '<button type="button"><slot /></button>' },
      Button: { template: '<button type="button"><slot /></button>' },
      Teleport: true,
      Transition: false,
    } } })
    wrappers.push(wrapper)
    await flushPromises()
    return wrapper
  }

  async function mountCenter() {
    const wrapper = await mountEntry({ recharge_center_enabled: true })
    wrapper.getComponent(ConsoleTabs).vm.$emit('update:modelValue', 'rechargeCenter')
    await flushPromises()
    return wrapper
  }

  function expectSafeOpenLinks(wrapper: ReturnType<typeof shallowMount>) {
    const frameUrl = wrapper.get('iframe').attributes('src')
    const links = wrapper.findAll('a[target="_blank"]').filter(link => link.attributes('href') === frameUrl)
    expect(links.length).toBeGreaterThan(0)
    for (const link of links) {
      expect(link.attributes('rel')).toBe('noopener noreferrer')
      expect(new URL(link.attributes('href')!).protocol).toMatch(/^https?:$/)
    }
  }

  it.each([undefined, false])('hides the external entry and iframe when the setting is %s', async flag => {
    const wrapper = await mountEntry({ recharge_center_enabled: flag })
    expect(wrapper.findComponent(ConsoleTabs).exists()).toBe(false)
    expect(wrapper.find('iframe').exists()).toBe(false)
    const vm = wrapper.vm as unknown as { activeTab: string }
    vm.activeTab = 'rechargeCenter'
    await flushPromises()
    expect(wrapper.find('iframe').exists()).toBe(false)
    expect(createOrder).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('hides the balance top-up tab when every payment method is switched off', async () => {
    const wrapper = await mountEntry({ methods: {}, recharge_center_enabled: true })
    // Only one tab remains, so the switcher itself is gone and the recharge centre is
    // the page rather than an empty "not available" panel parked behind a tab.
    expect(wrapper.findComponent(ConsoleTabs).exists()).toBe(false)
    expect(wrapper.text()).not.toContain(zh.payment.tabTopUp)
    wrapper.unmount()
  })

  it('opens on the Alipay / WeChat entry by default once it is enabled', async () => {
    const wrapper = await mountEntry({ recharge_center_enabled: true })
    const tabs = wrapper.getComponent(ConsoleTabs)
    expect(tabs.props('items').map((item: { key: string }) => item.key)).toEqual(['rechargeCenter', 'recharge'])
    expect(tabs.props('modelValue')).toBe('rechargeCenter')
    const iframe = wrapper.get('iframe')
    expect(iframe.attributes('src')).toContain('https://payment.example.test/recharge')
    expect(iframe.attributes('sandbox')).toBe(
      'allow-scripts allow-forms allow-same-origin allow-popups allow-popups-to-escape-sandbox'
    )
    expect(iframe.attributes('sandbox')).not.toContain('allow-top-navigation')
    expect(iframe.attributes('allow')).toBe('payment *')
    expect(iframe.attributes('allow')).not.toContain('clipboard-write')
    expect(zh.payment.tabRechargeCenter).toBe('支付宝 / 微信')
    expect(zh.payment.rechargeCenterTitle).toBe('支付宝 / 微信')
    expect(createOrder).not.toHaveBeenCalled()
    tabs.vm.$emit('update:modelValue', 'recharge')
    await flushPromises()
    expect(wrapper.find('iframe').exists()).toBe(false)
    wrapper.unmount()
  })

  it('stays on balance top-up when a link asks for it', async () => {
    routeState.query = { tab: 'recharge' }
    const wrapper = await mountEntry({ recharge_center_enabled: true })
    expect(wrapper.getComponent(ConsoleTabs).props('modelValue')).toBe('recharge')
    expect(wrapper.find('iframe').exists()).toBe(false)
    wrapper.unmount()
  })

  it('offers a new window after timeout without interrupting a slow checkout', async () => {
    const wrapper = await mountCenter()
    const frame = wrapper.get('iframe').element
    await vi.advanceTimersByTimeAsync(4999)
    expect(wrapper.find('.recharge-center-fallback').exists()).toBe(false)
    await vi.advanceTimersByTimeAsync(1)
    expect(wrapper.get('iframe').element).toBe(frame)
    expect(wrapper.get('.recharge-center-fallback').text()).toContain('payment.rechargeCenterNetworkBody')
    expect(wrapper.get('.recharge-center-fallback').attributes('role')).toBe('status')
    expectSafeOpenLinks(wrapper)
    expect(createOrder).not.toHaveBeenCalled()
    expect(vi.getTimerCount()).toBe(0)
    await wrapper.get('iframe').trigger('load')
    expect(wrapper.find('.recharge-center-fallback').exists()).toBe(false)
    expect(wrapper.get('iframe').element).toBe(frame)
    expect(wrapper.text()).toContain('payment.rechargeCenterNetworkHint')
  })

  it('offers a new window immediately on error and allows the same frame to recover', async () => {
    const wrapper = await mountCenter()
    const frame = wrapper.get('iframe').element
    await wrapper.get('iframe').trigger('error')
    expect(wrapper.get('.recharge-center-fallback').text()).toContain('payment.rechargeCenterNetworkTitle')
    expect(wrapper.get('iframe').element).toBe(frame)
    expectSafeOpenLinks(wrapper)
    expect(vi.getTimerCount()).toBe(0)
    await wrapper.get('iframe').trigger('load')
    expect(wrapper.find('.recharge-center-fallback').exists()).toBe(false)
    expect(wrapper.get('iframe').element).toBe(frame)
  })

  it('keeps fallback instructions after an opaque cross-origin load event', async () => {
    const wrapper = await mountCenter()
    const frame = wrapper.get('iframe')
    const readDocument = vi.fn(() => { throw new DOMException('Blocked cross-origin access', 'SecurityError') })
    Object.defineProperty(frame.element, 'contentDocument', { configurable: true, get: readDocument })
    await frame.trigger('load')
    await vi.advanceTimersByTimeAsync(5000)
    expect(wrapper.get('iframe').element).toBe(frame.element)
    expect(wrapper.find('.recharge-center-fallback').exists()).toBe(false)
    expect(wrapper.text()).toContain('payment.rechargeCenterNetworkHint')
    expectSafeOpenLinks(wrapper)
    expect(readDocument).not.toHaveBeenCalled()
    expect(createOrder).not.toHaveBeenCalled()
    expect(vi.getTimerCount()).toBe(0)
  })

  it('clears the old timer on tab switch and grants the next frame a full timeout', async () => {
    const wrapper = await mountCenter()
    await vi.advanceTimersByTimeAsync(4000)
    wrapper.getComponent(ConsoleTabs).vm.$emit('update:modelValue', 'recharge')
    await flushPromises()
    expect(vi.getTimerCount()).toBe(0)
    wrapper.getComponent(ConsoleTabs).vm.$emit('update:modelValue', 'rechargeCenter')
    await flushPromises()
    await vi.advanceTimersByTimeAsync(1000)
    expect(wrapper.find('.recharge-center-fallback').exists()).toBe(false)
    await vi.advanceTimersByTimeAsync(4000)
    expect(wrapper.find('.recharge-center-fallback').exists()).toBe(true)
  })

  it('clears the timer during payment and starts fresh when returning from an order', async () => {
    const wrapper = await mountCenter()
    const vm = wrapper.vm as unknown as { paymentPhase: string; paymentState: { orderId: number } }
    await vi.advanceTimersByTimeAsync(4000)
    vm.paymentState.orderId = 123
    vm.paymentPhase = 'paying'
    await flushPromises()
    expect(wrapper.find('iframe').exists()).toBe(false)
    expect(vi.getTimerCount()).toBe(0)
    vm.paymentState.orderId = 124
    await flushPromises()
    expect(vi.getTimerCount()).toBe(0)
    vm.paymentPhase = 'select'
    await flushPromises()
    await vi.advanceTimersByTimeAsync(1000)
    expect(wrapper.find('.recharge-center-fallback').exists()).toBe(false)
    await wrapper.get('iframe').trigger('load')
    await vi.advanceTimersByTimeAsync(5000)
    expect(wrapper.find('.recharge-center-fallback').exists()).toBe(false)
    expect(vi.getTimerCount()).toBe(0)
  })

  it('clears the timer on unmount', async () => {
    const wrapper = await mountCenter()
    expect(vi.getTimerCount()).toBe(1)
    wrapper.unmount()
    expect(vi.getTimerCount()).toBe(0)
    await vi.advanceTimersByTimeAsync(5000)
    expect(createOrder).not.toHaveBeenCalled()
  })

  it('starts timing when the default recharge center frame is mounted', async () => {
    const wrapper = await mountEntry({ recharge_center_enabled: true, balance_disabled: true })
    expect(wrapper.find('iframe').exists()).toBe(true)
    expect(vi.getTimerCount()).toBe(1)
    await wrapper.get('iframe').trigger('load')
    expect(vi.getTimerCount()).toBe(0)
  })

  it.each(['javascript:alert(1)', 'data:text/html,test', 'file:///tmp/test', 'md:hello', 'https://', ''])('rejects unsafe or invalid recharge center URL %s', async url => {
    const wrapper = await mountCenter()
    const vm = wrapper.vm as unknown as { appStore: { cachedPublicSettings: { custom_menu_items: { url: string }[] } } }
    vm.appStore.cachedPublicSettings.custom_menu_items[0].url = url
    await flushPromises()
    expect(wrapper.find('iframe').exists()).toBe(false)
    expect(wrapper.text()).toContain('payment.rechargeCenterUnavailable')
    expect(wrapper.find('a[target="_blank"]').exists()).toBe(false)
    expect(vi.getTimerCount()).toBe(0)
  })

  it.each(['https://payment.example.test/checkout', 'http://payment.example.test/checkout', '/checkout', '//payment.example.test/checkout'])('preserves supported checkout URL %s', async url => {
    const wrapper = await mountCenter()
    const vm = wrapper.vm as unknown as { appStore: { cachedPublicSettings: { custom_menu_items: { url: string }[] } } }
    vm.appStore.cachedPublicSettings.custom_menu_items[0].url = url
    await flushPromises()
    const frameUrl = wrapper.get('iframe').attributes('src')
    expect(frameUrl).toContain(url)
    const openLink = wrapper.get('.recharge-center-toolbar a')
    expect(openLink.attributes('href')).toBe(frameUrl)
    expect(openLink.attributes('target')).toBe('_blank')
    expect(openLink.attributes('rel')).toBe('noopener noreferrer')
    await wrapper.get('iframe').trigger('load')
    expect(vi.getTimerCount()).toBe(0)
  })

  it('replaces the frame on URL change and ignores old frame events', async () => {
    const wrapper = await mountCenter()
    const previousFrame = wrapper.get('iframe')
    const vm = wrapper.vm as unknown as { appStore: { cachedPublicSettings: { custom_menu_items: { url: string }[] } } }
    await vi.advanceTimersByTimeAsync(4000)
    vm.appStore.cachedPublicSettings.custom_menu_items[0].url = 'https://payment.example.test/next'
    await flushPromises()
    expect(wrapper.get('iframe').element).not.toBe(previousFrame.element)
    expect(wrapper.get('iframe').attributes('src')).toContain('https://payment.example.test/next')
    await previousFrame.trigger('load')
    await previousFrame.trigger('error')
    await vi.advanceTimersByTimeAsync(1000)
    expect(wrapper.find('.recharge-center-fallback').exists()).toBe(false)
    await vi.advanceTimersByTimeAsync(4000)
    expect(wrapper.find('.recharge-center-fallback').exists()).toBe(true)
    expectSafeOpenLinks(wrapper)
  })

  it('never renders hardcoded personal exchange referral links even when epusdt is enabled', async () => {
    const wrapper = await mountEntry()
    expect(wrapper.findAll('.signal-exchange-link')).toHaveLength(0)
    expect(wrapper.html()).not.toContain('mitnpkwxvfr')
    expect(wrapper.html()).not.toContain('bsmkweb')
    expect(createOrder).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('shows unavailable when both top-up and the external entry are disabled', async () => {
    const wrapper = await mountEntry({ balance_disabled: true, recharge_center_enabled: false })
    expect(wrapper.text()).toContain('payment.notAvailable')
    expect(wrapper.find('iframe').exists()).toBe(false)
    wrapper.unmount()
  })

  it('resolves non-legacy user custom recharge menus and switches between multiple channels', async () => {
    const wrapper = await mountCenter()
    const vm = wrapper.vm as unknown as {
      appStore: {
        cachedPublicSettings: {
          custom_menu_items: Array<{
            id: string
            label: string
            url: string
            visibility: 'user' | 'admin'
            sort_order: number
          }>
        }
      }
    }
    vm.appStore.cachedPublicSettings.custom_menu_items = [
      {
        id: 'shop-primary',
        label: '充值中心（100以上免手续费）',
        url: 'https://shop-a.example.test/checkout',
        visibility: 'user',
        sort_order: 0,
      },
      {
        id: 'shop-backup',
        label: '支付宝和微信充值入口',
        url: 'https://shop-b.example.test/checkout',
        visibility: 'user',
        sort_order: 1,
      },
    ]
    await flushPromises()

    expect(wrapper.get('iframe').attributes('src')).toContain('https://shop-a.example.test/checkout')
    const buttons = wrapper.findAll('.recharge-center-channel-btn')
    expect(buttons).toHaveLength(2)
    expect(buttons[0].attributes('aria-pressed')).toBe('true')
    expect(buttons[1].attributes('aria-pressed')).toBe('false')

    await buttons[1].trigger('click')
    await flushPromises()
    expect(wrapper.get('iframe').attributes('src')).toContain('https://shop-b.example.test/checkout')
    expect(wrapper.get('.recharge-center-toolbar a').attributes('href')).toContain('https://shop-b.example.test/checkout')
    expect(buttons[1].attributes('aria-pressed')).toBe('true')
  })
})

describe('PaymentView administrator tab layout', () => {
  const wrappers: ReturnType<typeof shallowMount>[] = []

  beforeEach(() => {
    authState.isAdmin = false
    vi.useRealTimers()
    routeState.path = '/purchase'
    routeState.query = {}
    window.localStorage.clear()
    createOrder.mockReset()
    updatePaymentConfig.mockReset().mockResolvedValue({})
  })

  afterEach(() => {
    authState.isAdmin = false
    wrappers.splice(0).forEach(wrapper => wrapper.unmount())
  })

  async function mountLayout(overrides: Partial<CheckoutInfoResponse> = {}) {
    const method = checkoutInfoFixture().data.methods.wxpay
    getCheckoutInfo.mockReset().mockResolvedValue(checkoutInfoFixture({
      methods: { wxpay: method, alipay: { ...method } },
      recharge_center_enabled: true,
      ...overrides,
    }))
    const wrapper = shallowMount(PaymentView, { global: { stubs: {
      AppLayout: { template: '<div><slot /></div>' },
      UButton: { template: '<button type="button"><slot /></button>' },
      Button: { template: '<button type="button"><slot /></button>' },
      Teleport: true,
      Transition: false,
    } } })
    wrappers.push(wrapper)
    await flushPromises()
    return wrapper
  }

  function tabKeys(wrapper: ReturnType<typeof shallowMount>) {
    return wrapper.getComponent(ConsoleTabs).props('items').map((item: { key: string }) => item.key)
  }

  it('shows the drag hint and reordering only to administrators', async () => {
    const userWrapper = await mountLayout()
    expect(userWrapper.find('[data-test="payment-tabs-admin-hint"]').exists()).toBe(false)
    expect(userWrapper.getComponent(ConsoleTabs).props('reorderable')).toBe(false)
    // The default star is still rendered for ordinary users.
    expect(userWrapper.getComponent(ConsoleTabs).props('defaultKey')).toBe('rechargeCenter')

    authState.isAdmin = true
    const adminWrapper = await mountLayout()
    expect(adminWrapper.get('[data-test="payment-tabs-admin-hint"]').getComponent(HelpTooltip).props('content')).toBe('payment.tabAdmin.dragHint')
    expect(adminWrapper.getComponent(ConsoleTabs).props('reorderable')).toBe(true)
  })

  it('lands on the administrator default tab and follows the configured order', async () => {
    const wrapper = await mountLayout({
      payment_tab_order: ['recharge', 'rechargeCenter'],
      payment_default_tab: 'recharge',
    })
    expect(tabKeys(wrapper)).toEqual(['recharge', 'rechargeCenter'])
    const tabs = wrapper.getComponent(ConsoleTabs)
    expect(tabs.props('modelValue')).toBe('recharge')
    expect(tabs.props('defaultKey')).toBe('recharge')
    expect(wrapper.find('iframe').exists()).toBe(false)
  })

  it('falls back to the first tab when no configuration was saved yet', async () => {
    const wrapper = await mountLayout()
    expect(tabKeys(wrapper)).toEqual(['rechargeCenter', 'recharge'])
    expect(wrapper.getComponent(ConsoleTabs).props('modelValue')).toBe('rechargeCenter')
    expect(wrapper.getComponent(ConsoleTabs).props('defaultKey')).toBe('rechargeCenter')
  })

  it('persists a dragged order immediately and keeps the default tab identity', async () => {
    authState.isAdmin = true
    const wrapper = await mountLayout()
    wrapper.getComponent(ConsoleTabs).vm.$emit('reorder', ['recharge', 'rechargeCenter'])
    await flushPromises()
    expect(updatePaymentConfig).toHaveBeenCalledWith({
      payment_tab_order: ['recharge', 'rechargeCenter'],
      payment_default_tab: 'rechargeCenter',
    })
    // The layout updates locally without a reload and the default follows its tab.
    expect(tabKeys(wrapper)).toEqual(['recharge', 'rechargeCenter'])
    expect(wrapper.getComponent(ConsoleTabs).props('defaultKey')).toBe('rechargeCenter')
  })

  it('persists a new default tab for administrators', async () => {
    authState.isAdmin = true
    const wrapper = await mountLayout()
    wrapper.getComponent(ConsoleTabs).vm.$emit('set-default', 'recharge')
    await flushPromises()
    expect(updatePaymentConfig).toHaveBeenCalledWith({
      payment_tab_order: ['rechargeCenter', 'recharge'],
      payment_default_tab: 'recharge',
    })
    expect(wrapper.getComponent(ConsoleTabs).props('defaultKey')).toBe('recharge')
  })

  it('ignores layout events from ordinary users', async () => {
    const wrapper = await mountLayout()
    wrapper.getComponent(ConsoleTabs).vm.$emit('reorder', ['recharge', 'rechargeCenter'])
    wrapper.getComponent(ConsoleTabs).vm.$emit('set-default', 'recharge')
    await flushPromises()
    expect(updatePaymentConfig).not.toHaveBeenCalled()
    expect(tabKeys(wrapper)).toEqual(['rechargeCenter', 'recharge'])
  })
})

describe('PaymentView subscription plan grid', () => {
  it.each([3, 4, 6])('keeps %i plans on the existing mobile/tablet/desktop grid', async (planCount) => {
    const wrapper = await mountSubscriptionPlanList(planCount)
    const cards = wrapper.findAllComponents(SubscriptionPlanCard)

    expect(cards).toHaveLength(planCount)
    expect([...(cards[0].element.parentElement?.classList ?? [])]).toEqual(expect.arrayContaining([
      'grid',
      'grid-cols-1',
      'sm:grid-cols-2',
      'lg:grid-cols-3',
    ]))
  })
})

describe('PaymentView recharge rate preview', () => {
  it('uses the selected payment method currency in both locale templates', async () => {
    translate.mockClear()
    routeState.path = '/purchase'
    routeState.query = {}
    getCheckoutInfo.mockReset().mockResolvedValue(checkoutInfoFixture({
      balance_recharge_multiplier: 0.5,
      methods: {
        stripe: {
          ...checkoutInfoFixture().data.methods.wxpay,
          currency: 'USD',
        },
      },
    }))

    const wrapper = shallowMount(PaymentView, {
      global: {
        stubs: {
          AppLayout: { template: '<div><slot /></div>' },
          UButton: { template: '<button type="button"><slot /></button>' },
          Button: { template: '<button type="button"><slot /></button>' },
          BaseDialog: { props: ['show'], template: '<div v-if="show"><slot /><slot name="footer" /></div>' },
          Teleport: true,
          Transition: false,
        },
      },
    })
    await flushPromises()
    wrapper.getComponent(AmountInput).vm.$emit('update:modelValue', 10)
    await flushPromises()

    expect(translate).toHaveBeenCalledWith('payment.rechargeRatePreview', {
      currency: 'USD',
      usd: '0.50',
    })
    expect(en.payment.rechargeRatePreview).toBe('Current rate: 1 {currency} = {usd} USD')
    expect(zh.payment.rechargeRatePreview).toBe('当前倍率：1 {currency} = {usd} USD')
  })
})

describe('PaymentView subscription confirmation amounts', () => {
  it('shows converted CNY pay amount using the subscription rate, not the balance multiplier', async () => {
    const wrapper = await mountSubscriptionConfirm({
      checkout: {
        balance_recharge_multiplier: 0.14,
        subscription_usd_to_cny_rate: 7.15,
      },
      method: {
        currency: 'CNY',
      },
      plan: {
        price: 9.99,
        original_price: 12.99,
      },
    })

    const text = wrapper.text()
    const convertedPrice = formatPaymentAmount(71.43, 'CNY')
    const convertedOriginalPrice = formatPaymentAmount(92.88, 'CNY')

    expect(text).toContain(convertedPrice)
    expect(text).toContain(convertedOriginalPrice)
    expect(text).not.toContain(formatPaymentAmount(9.99, 'CNY'))
    // 换算必须使用订阅汇率（×7.15），而不是余额倍率（÷0.14 = 71.36）
    expect(text).not.toContain(formatPaymentAmount(71.36, 'CNY'))
    expect(wrapper.findAll('button').some(button => button.text().includes(convertedPrice))).toBe(true)
  })

  it('keeps plan price when the subscription rate is not configured or payment currency is not CNY', async () => {
    // opt-in 回归锁：即使余额倍率已配置，未配置订阅汇率时 CNY 订阅仍按 price 直付
    const cnyWrapper = await mountSubscriptionConfirm({
      checkout: {
        balance_recharge_multiplier: 0.14,
        subscription_usd_to_cny_rate: 0,
      },
      method: {
        currency: 'CNY',
      },
      plan: {
        price: 7.99,
      },
    })

    expect(cnyWrapper.text()).toContain(formatPaymentAmount(7.99, 'CNY'))
    expect(cnyWrapper.text()).not.toContain(formatPaymentAmount(57.07, 'CNY'))
    expect(cnyWrapper.text()).not.toContain(formatPaymentAmount(57.13, 'CNY'))

    const usdWrapper = await mountSubscriptionConfirm({
      checkout: {
        subscription_usd_to_cny_rate: 7.15,
      },
      method: {
        currency: 'USD',
      },
      plan: {
        price: 7.99,
        original_price: 9.99,
      },
    })

    expect(usdWrapper.text()).toContain(formatPaymentAmount(7.99, 'USD'))
    expect(usdWrapper.text()).toContain(formatPaymentAmount(9.99, 'USD'))
  })

  it('adds fee rate after CNY rate conversion to match backend pay_amount', async () => {
    const wrapper = await mountSubscriptionConfirm({
      checkout: {
        subscription_usd_to_cny_rate: 7.15,
        recharge_fee_rate: 2.5,
      },
      method: {
        currency: 'CNY',
      },
      plan: {
        price: 9.99,
      },
    })

    const text = wrapper.text()
    const convertedPrice = formatPaymentAmount(71.43, 'CNY')
    const fee = formatPaymentAmount(1.79, 'CNY')
    const total = formatPaymentAmount(73.22, 'CNY')

    expect(text).toContain(convertedPrice)
    expect(text).toContain(fee)
    expect(text).toContain(total)
    expect(wrapper.findAll('button').some(button => button.text().includes(total))).toBe(true)
  })

  it('does not multiply CNY plan price on CNY gateway when subscription FX rate is enabled', async () => {
    const wrapper = await mountSubscriptionConfirm({
      checkout: {
        subscription_usd_to_cny_rate: 7.15,
      },
      method: {
        currency: 'CNY',
      },
      plan: {
        price: 99,
        currency: 'CNY',
      },
    })

    const text = wrapper.text()
    expect(text).toContain(formatPaymentAmount(99, 'CNY'))
    expect(text).not.toContain(formatPaymentAmount(707.85, 'CNY'))
    const submitBtn = wrapper.findAll('button').find(button => button.text().includes('payment.createOrder'))
    expect(submitBtn?.attributes('disabled')).toBeUndefined()
  })

  it('marks incompatible currency payment methods unavailable and disables submit', async () => {
    const wrapper = await mountSubscriptionConfirm({
      checkout: {
        subscription_usd_to_cny_rate: 7.15,
      },
      method: {
        currency: 'JPY',
      },
      plan: {
        price: 29,
        currency: 'USD',
      },
    })

    const submitBtn = wrapper.findAll('button').find(button => button.text().includes('payment.createOrder'))
    expect(submitBtn?.attributes('disabled')).toBeDefined()
  })
})

describe('PaymentView payment recovery', () => {
  beforeEach(() => {
    vi.useRealTimers()
    routeState.path = '/purchase'
    routeState.query = {}
    routerReplace.mockReset().mockResolvedValue(undefined)
    routerPush.mockReset().mockResolvedValue(undefined)
    routerResolve.mockClear()
    createOrder.mockReset()
    refreshUser.mockReset()
    fetchActiveSubscriptions.mockReset().mockResolvedValue(undefined)
    showError.mockReset()
    showInfo.mockReset()
    showWarning.mockReset()
    bridgeInvoke.mockReset()
    window.localStorage.clear()
    ;(window as Window & { WeixinJSBridge?: { invoke: typeof bridgeInvoke } }).WeixinJSBridge = undefined
  })

  it('restores a custom EasyPay method as the selected payment method', async () => {
    getCheckoutInfo.mockResolvedValue(checkoutInfoFixture({
      methods: {
        wxpay: checkoutInfoFixture().data.methods.wxpay,
        ldc: {
          daily_limit: 0,
          daily_used: 0,
          daily_remaining: 0,
          single_min: 0,
          single_max: 0,
          fee_rate: 0,
          available: true,
          display_name: 'LDC Pay',
        },
      },
    }))
    window.localStorage.setItem(PAYMENT_RECOVERY_STORAGE_KEY, JSON.stringify({
      orderId: 888,
      amount: 66,
      qrCode: 'ldc-qr',
      expiresAt: '2099-01-01T00:10:00.000Z',
      paymentType: 'ldc',
      payUrl: 'https://pay.example.com/ldc',
      outTradeNo: 'sub2_ldc_888',
      clientSecret: '',
      intentId: '',
      currency: '',
      countryCode: '',
      paymentEnv: '',
      payAmount: 66,
      orderType: 'balance',
      paymentMode: 'popup',
      resumeToken: '',
      createdAt: Date.now(),
    }))

    const wrapper = shallowMount(PaymentView, {
      global: {
        stubs: {
          AppLayout: {
            template: '<div><slot /></div>',
          },
          PaymentStatusPanel: {
            template: '<button data-test="payment-done" @click="$emit(\'done\')" />',
          },
          PaymentMethodSelector: {
            props: ['selected'],
            template: '<div data-test="method-selector">{{ selected }}</div>',
          },
          Teleport: true,
          Transition: false,
        },
      },
    })
    await flushPromises()
    await flushPromises()
    await wrapper.find('[data-test="payment-done"]').trigger('click')
    await flushPromises()

    expect(wrapper.find('[data-test="method-selector"]').text()).toBe('ldc')
  })
})

describe('PaymentView WeChat JSAPI flow', () => {
  beforeEach(() => {
    routeState.path = '/purchase'
    routeState.query = {
      wechat_resume: '1',
      wechat_resume_token: 'resume-token-123',
    }
    routerReplace.mockReset().mockResolvedValue(undefined)
    routerPush.mockReset().mockResolvedValue(undefined)
    routerResolve.mockClear()
    createOrder.mockReset()
    refreshUser.mockReset()
    fetchActiveSubscriptions.mockReset().mockResolvedValue(undefined)
    showError.mockReset()
    showInfo.mockReset()
    showWarning.mockReset()
    getCheckoutInfo.mockReset().mockResolvedValue(checkoutInfoFixture())
    bridgeInvoke.mockReset()
    window.localStorage.clear()
    ;(window as Window & { WeixinJSBridge?: { invoke: typeof bridgeInvoke } }).WeixinJSBridge = {
      invoke: bridgeInvoke,
    }
  })

  it('resets payment state and redirects to /payment/result after JSAPI reports success', async () => {
    createOrder.mockResolvedValue(jsapiOrderFixture('resume-token-123'))
    bridgeInvoke.mockImplementation((_action, _payload, callback) => {
      callback({ err_msg: 'get_brand_wcpay_request:ok' })
    })

    shallowMount(PaymentView, {
      global: {
        stubs: {
          Teleport: true,
          Transition: false,
        },
      },
    })
    await flushPromises()
    await flushPromises()

    expect(routerReplace).toHaveBeenCalledWith({ path: '/purchase', query: {} })
    expect(routerPush).toHaveBeenCalledWith({
      path: '/payment/result',
      query: {
        order_id: '123',
        out_trade_no: 'sub2_jsapi_123',
        resume_token: 'resume-token-123',
      },
    })
    expect(window.localStorage.getItem(PAYMENT_RECOVERY_STORAGE_KEY)).toBeNull()
  })

  it('resets payment state when JSAPI reports cancellation', async () => {
    createOrder.mockResolvedValue(jsapiOrderFixture('resume-token-cancel'))
    bridgeInvoke.mockImplementation((_action, _payload, callback) => {
      callback({ err_msg: 'get_brand_wcpay_request:cancel' })
    })

    shallowMount(PaymentView, {
      global: {
        stubs: {
          Teleport: true,
          Transition: false,
        },
      },
    })
    await flushPromises()
    await flushPromises()

    expect(showInfo).toHaveBeenCalledWith('payment.qr.cancelled')
    expect(routerPush).not.toHaveBeenCalled()
    expect(window.localStorage.getItem(PAYMENT_RECOVERY_STORAGE_KEY)).toBeNull()
  })

  it('clears stale recovery state when JSAPI never becomes available', async () => {
    vi.useFakeTimers()
    createOrder.mockResolvedValue(jsapiOrderFixture('resume-token-missing-bridge'))
    ;(window as Window & { WeixinJSBridge?: { invoke: typeof bridgeInvoke } }).WeixinJSBridge = undefined

    const wrapper = shallowMount(PaymentView, {
      global: {
        stubs: {
          Teleport: true,
          Transition: false,
        },
      },
    })

    await flushPromises()
    await vi.advanceTimersByTimeAsync(4000)
    await flushPromises()
    await flushPromises()

    expect(showError).toHaveBeenCalledWith(
      'payment.errors.wechatJsapiUnavailable payment.errors.wechatOpenInWeChatHint',
    )
    expect(routerPush).not.toHaveBeenCalled()
    expect(window.localStorage.getItem(PAYMENT_RECOVERY_STORAGE_KEY)).toBeNull()
    expect(wrapper.html()).not.toContain('payment-status-panel-stub')
  })

  it('clears a stale recovery snapshot before handling wechat resume callback params', async () => {
    createOrder.mockRejectedValueOnce(new Error('resume failed'))
    window.localStorage.setItem(PAYMENT_RECOVERY_STORAGE_KEY, JSON.stringify({
      orderId: 999,
      amount: 66,
      qrCode: 'stale-qr',
      expiresAt: '2099-01-01T00:10:00.000Z',
      paymentType: 'alipay',
      payUrl: 'https://pay.example.com/stale',
      outTradeNo: 'stale-out-trade-no',
      clientSecret: '',
      intentId: '',
      currency: '',
      countryCode: '',
      paymentEnv: '',
      payAmount: 66,
      orderType: 'balance',
      paymentMode: 'popup',
      resumeToken: '',
      createdAt: Date.UTC(2099, 0, 1, 0, 0, 0),
    }))

    shallowMount(PaymentView, {
      global: {
        stubs: {
          Teleport: true,
          Transition: false,
        },
      },
    })
    await flushPromises()
    await flushPromises()

    expect(createOrder).toHaveBeenCalledWith(expect.objectContaining({
      wechat_resume_token: 'resume-token-123',
    }))
    expect(window.localStorage.getItem(PAYMENT_RECOVERY_STORAGE_KEY)).toBeNull()
  })

  it('keeps subscription resume context for token-only WeChat callbacks', async () => {
    routeState.query = {
      wechat_resume: '1',
      wechat_resume_token: 'resume-subscription-7',
      payment_type: 'wxpay_direct',
      order_type: 'subscription',
      plan_id: '7',
    }
    getCheckoutInfo.mockResolvedValue(checkoutInfoWithPlansFixture())
    createOrder.mockResolvedValue(oauthOrderFixture())

    const originalLocation = window.location
    const locationState = {
      href: 'http://localhost/purchase',
      origin: 'http://localhost',
    }
    Object.defineProperty(window, 'location', {
      configurable: true,
      value: locationState,
    })

    shallowMount(PaymentView, {
      global: {
        stubs: {
          Teleport: true,
          Transition: false,
        },
      },
    })
    await flushPromises()
    await flushPromises()

    expect(routerReplace).toHaveBeenCalledWith({ path: '/purchase', query: {} })
    expect(createOrder).toHaveBeenCalledWith(expect.objectContaining({
      payment_type: 'wxpay',
      order_type: 'subscription',
      plan_id: 7,
      wechat_resume_token: 'resume-subscription-7',
    }))
    expect(locationState.href).toContain('/api/v1/auth/oauth/wechat/payment/start?')
    expect(new URL(locationState.href, 'http://localhost').searchParams.get('redirect')).toBe(
      '/purchase?from=wechat&payment_type=wxpay&order_type=subscription&plan_id=7',
    )

    Object.defineProperty(window, 'location', {
      configurable: true,
      value: originalLocation,
    })
  })

  it('falls back to QR flow when mobile WeChat payment is unavailable', async () => {
    routeState.query = {
      wechat_resume: '1',
      wechat_resume_token: 'resume-token-h5',
      payment_type: 'wxpay_direct',
    }
    createOrder
      .mockRejectedValueOnce({ reason: 'WECHAT_H5_NOT_AUTHORIZED' })
      .mockResolvedValueOnce({
        order_id: 778,
        amount: 88,
        pay_amount: 88,
        fee_rate: 0,
        expires_at: '2099-01-01T00:10:00.000Z',
        payment_type: 'wxpay',
        qr_code: 'weixin://wxpay/bizpayurl?pr=fallback-native',
        out_trade_no: 'sub2_qr_778',
      })

    shallowMount(PaymentView, {
      global: {
        stubs: {
          Teleport: true,
          Transition: false,
        },
      },
    })
    await flushPromises()
    await flushPromises()

    expect(createOrder).toHaveBeenNthCalledWith(1, expect.objectContaining({
      payment_type: 'wxpay',
      is_mobile: true,
      wechat_resume_token: 'resume-token-h5',
    }))
    expect(createOrder).toHaveBeenNthCalledWith(2, expect.objectContaining({
      payment_type: 'wxpay',
      is_mobile: false,
      payment_source: 'hosted_redirect',
    }))
    expect(showWarning).toHaveBeenCalledWith('payment.errors.mobilePaymentFallbackToQr')
    expect(showError).not.toHaveBeenCalled()
    expect(window.localStorage.getItem(PAYMENT_RECOVERY_STORAGE_KEY)).toContain('weixin://wxpay/bizpayurl?pr=fallback-native')
  })
})

describe('PaymentView instance recharge terms', () => {
  async function mountRechargeConfirm(options: {
    checkout?: Partial<CheckoutInfoResponse>
    method?: Partial<MethodLimit>
    amount?: number
  } = {}) {
    vi.useRealTimers()
    routeState.path = '/purchase'
    routeState.query = {}
    routerReplace.mockReset().mockResolvedValue(undefined)
    routerPush.mockReset().mockResolvedValue(undefined)
    routerResolve.mockClear()
    createOrder.mockReset()
    refreshUser.mockReset()
    fetchActiveSubscriptions.mockReset().mockResolvedValue(undefined)
    showError.mockReset()
    showInfo.mockReset()
    showWarning.mockReset()
    const base = checkoutInfoFixture(options.checkout).data
    getCheckoutInfo.mockReset().mockResolvedValue({
      data: {
        ...base,
        methods: {
          wxpay: {
            ...base.methods.wxpay,
            ...options.method,
          },
        },
      },
    })
    bridgeInvoke.mockReset()
    window.localStorage.clear()

    const wrapper = shallowMount(PaymentView, {
      global: {
        stubs: {
          AppLayout: {
            template: '<div><slot /></div>',
          },
          UButton: { template: '<button type="button"><slot /></button>' },
          Button: { template: '<button type="button"><slot /></button>' },
          BaseDialog: { props: ['show'], template: '<div v-if="show"><slot /><slot name="footer" /></div>' },
          Teleport: true,
          Transition: false,
        },
      },
    })
    await flushPromises()
    await flushPromises()
    if (options.amount != null) {
      const vm = wrapper.vm as unknown as { amount: number | null }
      vm.amount = options.amount
      await flushPromises()
    }
    return wrapper
  }

  it('shows fee and actual pay from the selected provider override when global fee is 0', async () => {
    const wrapper = await mountRechargeConfirm({
      checkout: { recharge_fee_rate: 0 },
      method: { recharge_fee_rate: 2 },
      amount: 2000,
    })
    const text = wrapper.text()
    expect(text).toContain('payment.fee')
    expect(text).toContain(formatPaymentAmount(40, 'CNY'))
    expect(text).toContain('payment.actualPay')
    expect(text).toContain(formatPaymentAmount(2040, 'CNY'))
  })

  it('shows credited balance from the selected provider multiplier when global multiplier is 1', async () => {
    const wrapper = await mountRechargeConfirm({
      checkout: { balance_recharge_multiplier: 1, recharge_fee_rate: 0 },
      method: { balance_recharge_multiplier: 1.02 },
      amount: 2000,
    })
    const text = wrapper.text()
    expect(text).toContain('payment.creditedBalance')
    expect(text).toContain('2040.00')
    expect(text).toContain('payment.rechargeRatePreview')
  })

  it('keeps using the global fee when the selected provider does not override it', async () => {
    const wrapper = await mountRechargeConfirm({
      checkout: { recharge_fee_rate: 2.5 },
      amount: 100,
    })
    const text = wrapper.text()
    expect(text).toContain('payment.fee')
    expect(text).toContain(formatPaymentAmount(2.5, 'CNY'))
    expect(text).toContain(formatPaymentAmount(102.5, 'CNY'))
  })
})

describe('PaymentView key rotation gate', () => {
  afterEach(() => {
    keyRotationGateMock.requiredRef.value = false
    keyRotationGateMock.statusRef.value = null
  })

  it('replaces the recharge center with the remediation card when blocked', async () => {
    vi.useRealTimers()
    routeState.path = '/purchase'
    routeState.query = {}
    getCheckoutInfo.mockReset().mockResolvedValue(checkoutInfoFixture())
    keyRotationGateMock.requiredRef.value = true
    keyRotationGateMock.statusRef.value = {
      enabled: true,
      required: true,
      cutoff: '2026-11-21T00:00:00+08:00',
      active_key_count: 1,
      compliant_key_count: 0,
      pending_key_count: 1,
      reason: 'rotation_required',
      error_code: 'KEY_ROTATION_REQUIRED',
      remediation_path: '/keys',
    }

    const wrapper = shallowMount(PaymentView, {
      global: {
        stubs: {
          AppLayout: { template: '<div><slot /></div>' },
          UButton: { template: '<button type="button"><slot /></button>' },
          Button: { template: '<button type="button"><slot /></button>' },
          BaseDialog: { props: ['show'], template: '<div v-if="show"><slot /><slot name="footer" /></div>' },
          Teleport: true,
          Transition: false,
        },
      },
    })
    await flushPromises()
    await flushPromises()

    expect(wrapper.find('key-rotation-gate-notice-stub').exists()).toBe(true)
    expect(wrapper.text()).not.toContain('payment.createOrder')
  })

  it('renders unified RechargeMethodNav on select phase so users can switch to USDT or redeem code', async () => {
    vi.useRealTimers()
    routeState.path = '/purchase'
    routeState.query = {}
    getCheckoutInfo.mockReset().mockResolvedValue(checkoutInfoFixture())

    const wrapper = shallowMount(PaymentView, {
      global: {
        stubs: {
          AppLayout: { template: '<div><slot /></div>' },
          UButton: { template: '<button type="button"><slot /></button>' },
          Button: { template: '<button type="button"><slot /></button>' },
          BaseDialog: { props: ['show'], template: '<div v-if="show"><slot /><slot name="footer" /></div>' },
          Teleport: true,
          Transition: false,
        },
      },
    })
    await flushPromises()
    await flushPromises()

    const nav = wrapper.find('recharge-method-nav-stub')
    expect(nav.exists()).toBe(true)
    expect(nav.attributes('active')).toBe('payment')
    expect(nav.attributes('redeemenabled')).toBe('true')
    wrapper.unmount()
  })

  it('redirects /purchase?tab=redeem directly to /redeem without fetching checkout info', async () => {
    vi.useRealTimers()
    routeState.path = '/purchase'
    routeState.query = { tab: 'redeem' }
    getCheckoutInfo.mockReset()
    routerReplace.mockReset()

    const wrapper = shallowMount(PaymentView, {
      global: {
        stubs: {
          AppLayout: { template: '<div><slot /></div>' },
          UButton: { template: '<button type="button"><slot /></button>' },
          Button: { template: '<button type="button"><slot /></button>' },
          BaseDialog: { props: ['show'], template: '<div v-if="show"><slot /><slot name="footer" /></div>' },
          Teleport: true,
          Transition: false,
        },
      },
    })
    await flushPromises()

    expect(routerReplace).toHaveBeenCalledWith('/redeem')
    expect(getCheckoutInfo).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('keeps header/method nav visible on cold load, delays skeleton 180ms, and hydrates warm revisits at 0ms', async () => {
    vi.useFakeTimers()
    let coldWrapper: ReturnType<typeof shallowMount> | null = null
    let warmWrapper: ReturnType<typeof shallowMount> | null = null
    try {
      routeState.path = '/purchase'
      routeState.query = {}
      let resolveCold!: (value: ReturnType<typeof checkoutInfoFixture>) => void
      getCheckoutInfo.mockReset().mockImplementationOnce(
        () => new Promise(resolve => { resolveCold = resolve }),
      )

      const stubs = {
        AppLayout: { template: '<div><slot /></div>' },
        UButton: { template: '<button type="button"><slot /></button>' },
        Button: { template: '<button type="button"><slot /></button>' },
        BaseDialog: { props: ['show'], template: '<div v-if="show"><slot /><slot name="footer" /></div>' },
        Teleport: true,
        Transition: false,
      }

      coldWrapper = shallowMount(PaymentView, { global: { stubs } })
      // Chrome stays visible immediately; skeleton must not flash before 180ms.
      expect(coldWrapper.find('user-page-header-stub').exists()).toBe(true)
      expect(coldWrapper.find('recharge-method-nav-stub').exists()).toBe(true)
      expect(coldWrapper.find('[data-testid="payment-skeleton"]').exists()).toBe(false)

      await vi.advanceTimersByTimeAsync(180)
      expect(coldWrapper.find('[data-testid="payment-skeleton"]').exists()).toBe(true)

      resolveCold(checkoutInfoFixture())
      await flushPromises()
      expect(coldWrapper.find('[data-testid="payment-skeleton"]').exists()).toBe(false)
      coldWrapper.unmount()
      coldWrapper = null

      // Warm revisit: hydrates synchronously from viewCache with zero skeleton even while refresh stays pending.
      getCheckoutInfo.mockReset().mockImplementationOnce(() => new Promise(() => {}))
      warmWrapper = shallowMount(PaymentView, { global: { stubs } })
      expect(warmWrapper.find('[data-testid="payment-skeleton"]').exists()).toBe(false)
      expect(warmWrapper.text()).toContain('payment.createOrder')
      await vi.advanceTimersByTimeAsync(500)
      expect(warmWrapper.find('[data-testid="payment-skeleton"]').exists()).toBe(false)
    } finally {
      coldWrapper?.unmount()
      warmWrapper?.unmount()
      vi.useRealTimers()
    }
  })

  it('hides main-site recharge center iframe and blocks subscription deep-link for subsite users on main host, while passing explicit return_url', async () => {
    authState.isSubsiteUser = true
    try {
      routeState.path = '/purchase'
      routeState.query = { tab: 'subscription' }
      getCheckoutInfo.mockReset().mockResolvedValue(
        checkoutInfoFixture({
          recharge_center_enabled: true,
          payment_default_tab: 'rechargeCenter',
          plans: [
            {
              id: 7,
              name: 'Main Plan',
              price: 99,
              group_id: 1,
              group_platform: 'anthropic',
              validity_days: 30,
              rate_multiplier: 1,
            } as SubscriptionPlan,
          ],
        }),
      )
      createOrder.mockReset().mockResolvedValue({
        order_id: 501,
        amount: 20,
        pay_amount: 20,
        fee_rate: 0,
        qr_code: 'https://pay.example.test/qr/501',
        expires_at: '2099-01-01T00:10:00.000Z',
      })

      const wrapper = shallowMount(PaymentView, {
        global: {
          stubs: {
            AppLayout: { template: '<div><slot /></div>' },
            UButton: { template: '<button type="button" @click="$emit(\'click\')"><slot /></button>' },
            Button: { template: '<button type="button" @click="$emit(\'click\')"><slot /></button>' },
            BaseDialog: { props: ['show'], template: '<div v-if="show"><slot /><slot name="footer" /></div>' },
            Teleport: true,
            Transition: false,
          },
        },
      })
      await flushPromises()

      // Main-site recharge center iframe and subscription plan cards must NEVER render for subsite users.
      expect(wrapper.find('iframe').exists()).toBe(false)
      expect(wrapper.find('#payment-view-panel-rechargeCenter').exists()).toBe(false)
      expect(wrapper.findAllComponents(SubscriptionPlanCard)).toHaveLength(0)
      expect(wrapper.find('#payment-view-panel-recharge').exists()).toBe(true)

      // Submitting balance top-up passes explicit current-origin /payment/result return_url.
      const vm = wrapper.vm as unknown as { amount: number | null; handleSubmitRecharge: () => Promise<void> }
      vm.amount = 20
      await vm.handleSubmitRecharge()
      await flushPromises()

      expect(createOrder).toHaveBeenCalledTimes(1)
      expect(createOrder.mock.calls[0]?.[0]).toMatchObject({
        order_type: 'balance',
        return_url: `${window.location.origin}/payment/result`,
      })
      wrapper.unmount()
    } finally {
      authState.isSubsiteUser = false
    }
  })
})
