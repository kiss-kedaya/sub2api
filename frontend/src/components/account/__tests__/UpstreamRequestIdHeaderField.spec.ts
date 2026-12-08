import { afterEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import UpstreamRequestIdHeaderField from '../UpstreamRequestIdHeaderField.vue'

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string, params?: Record<string, unknown>) =>
        params?.platform ? `${key}:${String(params.platform)}` : key,
    }),
  }
})

function mountField(props: Record<string, unknown>) {
  return mount(UpstreamRequestIdHeaderField, {
    attachTo: document.body,
    props,
    global: {
      // The help popover teleports to <body>; a Teleport stub would swallow it.
      stubs: {},
    },
  })
}

// HelpTooltip renders its help in a popover that mounts when opened (hover), in <body>.
async function openHelp(wrapper: ReturnType<typeof mountField>) {
  await wrapper.get('.group').trigger('mouseenter')
  await flushPromises()
  const tooltip = document.body.querySelector<HTMLElement>('[role="tooltip"]')
  return { text: `${wrapper.text()} ${tooltip?.textContent ?? ''}`, tooltip }
}

afterEach(() => {
  document.body.innerHTML = ''
})
enableAutoUnmount(afterEach)

describe('UpstreamRequestIdHeaderField', () => {
  it('lists relay and official header examples for API key accounts', async () => {
    const wrapper = mountField({ platform: 'openai', type: 'apikey' })
    const { text } = await openHelp(wrapper)

    expect(text).toContain('admin.accounts.upstreamRequestIdHeaderHelp.intro')
    expect(text).toContain('admin.accounts.upstreamRequestIdHeaderHelp.examplesTitle')
    expect(text).toContain('X-Client-Request-ID')
    expect(text).toContain('admin.accounts.upstreamRequestIdHeaderHelp.sub2apiNote')
    expect(text).toContain('X-Oneapi-Request-Id')
    expect(text).toContain('admin.accounts.upstreamRequestIdHeaderHelp.official:OpenAI')
    expect(text).toContain('x-request-id')
  })

  it('lists only the official header for accounts that connect to the platform directly', async () => {
    const wrapper = mountField({ platform: 'anthropic', type: 'oauth' })
    const { text } = await openHelp(wrapper)

    expect(text).toContain('admin.accounts.upstreamRequestIdHeaderHelp.official:Anthropic')
    expect(text).toContain('request-id')
    expect(text).not.toContain('X-Client-Request-ID')
    expect(text).not.toContain('X-Oneapi-Request-Id')
  })

  it('omits the examples section when no header is known for the platform', async () => {
    const wrapper = mountField({ platform: 'kimi', type: 'oauth' })
    const { text, tooltip } = await openHelp(wrapper)

    expect(text).toContain('admin.accounts.upstreamRequestIdHeaderHelp.intro')
    expect(text).not.toContain('admin.accounts.upstreamRequestIdHeaderHelp.examplesTitle')
    expect(wrapper.findAll('code')).toHaveLength(0)
    expect(tooltip?.querySelectorAll('code') ?? []).toHaveLength(0)
  })

  it('colours the examples with theme tokens, not the old dark-bubble palette', async () => {
    // The bubble follows the site theme. Fixed light-on-dark colours (white chips,
    // gray-300/400 text) are unreadable on a light bubble.
    const wrapper = mountField({ platform: 'openai', type: 'apikey' })
    const { tooltip } = await openHelp(wrapper)

    const rows = tooltip?.querySelectorAll('[data-test="header-example"]') ?? []
    expect(rows.length).toBeGreaterThan(0)
    const markup = tooltip?.innerHTML ?? ''
    expect(markup).not.toMatch(/text-white|bg-white\/10|text-gray-(300|400)/)
    for (const row of rows) {
      expect(row.querySelector('code')?.className).toContain('text-highlighted')
      expect(row.querySelector('code')?.className).toContain('bg-elevated')
    }
  })

  it('binds the header name through v-model', async () => {
    const wrapper = mountField({ platform: 'openai', type: 'apikey', modelValue: 'X-Request-ID' })
    const input = wrapper.get('[data-testid="upstream-request-id-header"]')
    expect((input.element as HTMLInputElement).value).toBe('X-Request-ID')

    await input.setValue('X-Oneapi-Request-Id')
    expect(wrapper.emitted('update:modelValue')?.at(-1)).toEqual(['X-Oneapi-Request-Id'])
  })

  it('auto-detects via preview credentials, fills detected header, and switches between candidates', async () => {
    const detectPreviewFn = vi.fn().mockResolvedValue({
      detected_header: 'X-Client-Request-ID',
      candidates: [
        { header: 'X-Client-Request-ID', source: 'known' },
        { header: 'x-request-id', source: 'known' },
      ],
      status_code: 200,
      found: true,
    })

    const wrapper = mountField({
      platform: 'openai',
      type: 'apikey',
      modelValue: '',
      detectCredentials: { platform: 'openai', type: 'apikey', base_url: 'https://relay.example.com/v1' },
      detectPreviewFn,
    })

    await wrapper.get('[data-testid="detect-upstream-request-id-header-btn"]').trigger('click')
    await flushPromises()

    expect(detectPreviewFn).toHaveBeenCalledWith({
      platform: 'openai',
      type: 'apikey',
      base_url: 'https://relay.example.com/v1',
    })
    expect(wrapper.emitted('update:modelValue')?.at(-1)).toEqual(['X-Client-Request-ID'])
    expect(wrapper.find('[data-testid="detect-upstream-request-id-found"]').exists()).toBe(true)

    await wrapper.get('[data-testid="detect-candidate-x-request-id"]').trigger('click')
    expect(wrapper.emitted('update:modelValue')?.at(-1)).toEqual(['x-request-id'])
  })

  it('auto-detects saved account via detectFn and respects detectBlockedReason', async () => {
    const detectFn = vi.fn().mockResolvedValue({
      detected_header: 'X-Oneapi-Request-Id',
      candidates: [{ header: 'X-Oneapi-Request-Id', source: 'known' }],
      status_code: 401,
      found: true,
    })

    const wrapper = mountField({
      platform: 'openai',
      type: 'apikey',
      accountId: 42,
      detectFn,
    })

    await wrapper.get('[data-testid="detect-upstream-request-id-header-btn"]').trigger('click')
    await flushPromises()
    expect(detectFn).toHaveBeenCalledWith(42)
    expect(wrapper.emitted('update:modelValue')?.at(-1)).toEqual(['X-Oneapi-Request-Id'])

    await wrapper.setProps({ detectBlockedReason: 'Re-enter key for edited base URL' })
    const btn = wrapper.get('[data-testid="detect-upstream-request-id-header-btn"]')
    expect(btn.attributes('disabled')).toBeDefined()
    expect(wrapper.get('[data-testid="detect-upstream-request-id-blocked"]').text()).toContain('Re-enter key')
  })

  it('preserves existing value when no request ID header is found', async () => {
    const detectPreviewFn = vi.fn().mockResolvedValue({
      detected_header: '',
      candidates: [],
      status_code: 401,
      found: false,
    })

    const wrapper = mountField({
      platform: 'openai',
      type: 'apikey',
      modelValue: 'x-custom-id',
      detectCredentials: { platform: 'openai', type: 'apikey', base_url: 'https://relay.example.com/v1' },
      detectPreviewFn,
    })

    await wrapper.get('[data-testid="detect-upstream-request-id-header-btn"]').trigger('click')
    await flushPromises()

    expect(wrapper.emitted('update:modelValue')).toBeUndefined()
    expect(wrapper.find('[data-testid="detect-upstream-request-id-not-found"]').exists()).toBe(true)
  })

  it('opens help examples on keyboard focus so example buttons are keyboard-reachable', async () => {
    const wrapper = mountField({ platform: 'openai', type: 'apikey', modelValue: '' })
    await wrapper.get('.group').trigger('focusin')
    await flushPromises()

    const tooltip = document.body.querySelector<HTMLElement>('[role="tooltip"]')
    const exampleBtn = tooltip?.querySelector<HTMLButtonElement>('[data-test="header-example"] button')
    expect(exampleBtn).not.toBeNull()
    exampleBtn?.click()
    await flushPromises()
    expect(wrapper.emitted('update:modelValue')?.at(-1)).toEqual(['X-Client-Request-ID'])
  })

  it('invalidates in-flight and completed detection results when connection settings change', async () => {
    let resolveProbe!: (value: {
      detected_header: string
      candidates: Array<{ header: string; source: string }>
      status_code: number
      found: boolean
    }) => void
    const detectPreviewFn = vi.fn().mockImplementation(
      () =>
        new Promise((resolve) => {
          resolveProbe = resolve
        })
    )

    const wrapper = mountField({
      platform: 'openai',
      type: 'apikey',
      modelValue: '',
      detectCredentials: {
        platform: 'openai',
        type: 'apikey',
        base_url: 'https://relay-a.example.com/v1',
        api_key: 'key-a',
      },
      detectPreviewFn,
    })

    await wrapper.get('[data-testid="detect-upstream-request-id-header-btn"]').trigger('click')
    await wrapper.setProps({
      detectCredentials: {
        platform: 'openai',
        type: 'apikey',
        base_url: 'https://relay-b.example.com/v1',
        api_key: 'key-a',
      },
    })

    resolveProbe({
      detected_header: 'X-Client-Request-ID',
      candidates: [{ header: 'X-Client-Request-ID', source: 'known' }],
      status_code: 200,
      found: true,
    })
    await flushPromises()

    expect(wrapper.emitted('update:modelValue')).toBeUndefined()
    expect(wrapper.find('[data-testid="detect-upstream-request-id-found"]').exists()).toBe(false)
  })
})
