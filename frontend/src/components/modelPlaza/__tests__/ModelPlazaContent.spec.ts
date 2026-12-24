import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { nextTick } from 'vue'
import { mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import ModelPlazaContent from '../ModelPlazaContent.vue'

vi.mock('vue-i18n', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-i18n')>()
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string) => key,
    }),
  }
})

describe('ModelPlazaContent', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
  })

  afterEach(() => {
    vi.useRealTimers()
  })

  it('renders custom subsite Markdown pricing notes and strips external images and scripts', () => {
    const wrapper = mount(ModelPlazaContent, {
      props: {
        loading: false,
        response: {
          description: [
            '### 分站价格说明',
            '- 充值比例 **1R=1USD**',
            '- ![tracker](https://evil.example.test/pixel.png)',
            '- [客服入口](https://support.example.test)',
            '<script>window.__xss = 1</script>',
          ].join('\n'),
          description_is_subsite: true,
          groups: [],
        },
      },
      global: {
        stubs: {
          UserPageHeader: true,
          Icon: true,
          PlazaFilterBar: true,
          PlazaGroupSection: true,
        },
      },
    })

    const descEl = wrapper.find('.plaza-description')
    expect(descEl.exists()).toBe(true)
    expect(descEl.html()).toContain('分站价格说明')
    expect(descEl.html()).toContain('<strong>1R=1USD</strong>')
    expect(descEl.html()).toContain('https://support.example.test')
    expect(descEl.find('img').exists()).toBe(false)
    expect(descEl.find('script').exists()).toBe(false)
  })

  it('hides description block when description is empty', () => {
    const wrapper = mount(ModelPlazaContent, {
      props: {
        loading: false,
        response: {
          description: '   ',
          groups: [],
        },
      },
      global: {
        stubs: {
          UserPageHeader: true,
          Icon: true,
          PlazaFilterBar: true,
          PlazaGroupSection: true,
        },
      },
    })

    expect(wrapper.find('.plaza-description').exists()).toBe(false)
  })

  it('matches DeepSeek tool rows by endpoint path, short alias, and localized title in search', async () => {
    const wrapper = mount(ModelPlazaContent, {
      props: {
        loading: false,
        response: {
          description: '',
          groups: [
            {
              id: 99,
              name: 'DeepSeek',
              description: '',
              platform: 'deepseek',
              subscription_type: 'standard',
              rate_multiplier: 0.3,
              peak_rate_enabled: false,
              peak_start: '',
              peak_end: '',
              peak_rate_multiplier: 1,
              is_exclusive: false,
              image_rate_independent: false,
              image_rate_multiplier: 1,
              long_context_pricing_enabled: false,
              models: [
                {
                  name: 'deepseek-tools-tts',
                  platform: 'deepseek',
                  pricing: {
                    billing_mode: 'per_request',
                    input_price: null,
                    output_price: null,
                    cache_write_price: null,
                    cache_read_price: null,
                    image_input_price: null,
                    image_output_price: null,
                    per_request_price: 300,
                    intervals: [],
                  },
                  official_pricing: {
                    input_price: null,
                    output_price: null,
                    cache_write_price: null,
                    cache_read_price: null,
                    per_request_price: 300,
                  },
                },
              ],
            },
          ],
        },
      },
      global: {
        stubs: {
          UserPageHeader: true,
          Icon: true,
          PlazaFilterBar: {
            props: ['search'],
            emits: ['update:search'],
            template: '<input data-testid="search" :value="search" @input="$emit(\'update:search\', $event.target.value)" />',
          },
          PlazaGroupSection: {
            props: ['group'],
            template: '<div data-testid="group">{{ group.models.map(m => m.name).join(",") }}</div>',
          },
        },
      },
    })

    vi.useFakeTimers()
    try {
      for (const q of ['/v1/tools/tts', 'deepseek-tts', '语音合成', 'Speech TTS']) {
        await wrapper.find('[data-testid="search"]').setValue(q)
        vi.advanceTimersByTime(120)
        await nextTick()
        expect(wrapper.find('[data-testid="group"]').text()).toBe('deepseek-tools-tts')
      }
      await wrapper.find('[data-testid="search"]').setValue('nonexistent-xyz')
      // Before the 120ms debounce expires, the previous match remains rendered while input echoes immediately.
      expect(wrapper.find('[data-testid="group"]').exists()).toBe(true)
      vi.advanceTimersByTime(120)
      await nextTick()
      expect(wrapper.find('[data-testid="group"]').exists()).toBe(false)

      // Clearing search to empty string restores results immediately without waiting for debounce.
      await wrapper.find('[data-testid="search"]').setValue('')
      await nextTick()
      expect(wrapper.find('[data-testid="group"]').text()).toBe('deepseek-tools-tts')
    } finally {
      vi.useRealTimers()
    }
  })

  it('orders groups by custom sort_order when provided and falls back to effective rate ascending when omitted', () => {
    const baseGroup = {
      description: '',
      platform: 'openai',
      subscription_type: 'standard',
      peak_rate_enabled: false,
      peak_start: '',
      peak_end: '',
      peak_rate_multiplier: 1,
      is_exclusive: false,
      image_rate_independent: false,
      image_rate_multiplier: 1,
      long_context_pricing_enabled: false,
      models: [{ name: 'gpt-5', platform: 'openai', pricing: null, official_pricing: null }],
    }

    const customWrapper = mount(ModelPlazaContent, {
      props: {
        loading: false,
        response: {
          description: '',
          groups: [
            { ...baseGroup, id: 1, name: '3', rate_multiplier: 1.1, sort_order: 20 },
            { ...baseGroup, id: 2, name: '1', rate_multiplier: 1.9, sort_order: 0 },
            { ...baseGroup, id: 3, name: '2', rate_multiplier: 1.5, sort_order: 10 },
          ],
        },
      },
      global: {
        stubs: {
          UserPageHeader: true,
          Icon: true,
          PlazaFilterBar: true,
          PlazaGroupSection: {
            props: ['group'],
            template: '<div data-testid="group-name">{{ group.name }}</div>',
          },
        },
      },
    })
    expect(customWrapper.findAll('[data-testid="group-name"]').map((n) => n.text())).toEqual(['1', '2', '3'])

    const defaultWrapper = mount(ModelPlazaContent, {
      props: {
        loading: false,
        response: {
          description: '',
          groups: [
            { ...baseGroup, id: 1, name: 'Expensive', rate_multiplier: 2.0 },
            { ...baseGroup, id: 2, name: 'Cheap', rate_multiplier: 1.0 },
          ],
        },
      },
      global: {
        stubs: {
          UserPageHeader: true,
          Icon: true,
          PlazaFilterBar: true,
          PlazaGroupSection: {
            props: ['group'],
            template: '<div data-testid="group-name">{{ group.name }}</div>',
          },
        },
      },
    })
    expect(defaultWrapper.findAll('[data-testid="group-name"]').map((n) => n.text())).toEqual(['Cheap', 'Expensive'])
  })

  it('hides UserPageHeader when embedded, shows skeleton while loading, and provides inline retry on error', async () => {
    const loadingWrapper = mount(ModelPlazaContent, {
      props: { loading: true, embedded: true, response: null },
      global: {
        stubs: {
          UserPageHeader: { template: '<div data-testid="plaza-header" />' },
          Icon: true,
          PlazaFilterBar: true,
          PlazaGroupSection: true,
        },
      },
    })
    expect(loadingWrapper.find('[data-testid="plaza-header"]').exists()).toBe(false)
    expect(loadingWrapper.find('[data-testid="plaza-loading-skeleton"]').exists()).toBe(true)
    loadingWrapper.unmount()

    const onRetry = vi.fn()
    const errorWrapper = mount(ModelPlazaContent, {
      props: { loading: false, error: true, response: null, onRetry },
      global: {
        stubs: {
          UserPageHeader: { template: '<div data-testid="plaza-header" />' },
          Icon: true,
          PlazaFilterBar: true,
          PlazaGroupSection: true,
        },
      },
    })
    expect(errorWrapper.find('[data-testid="plaza-header"]').exists()).toBe(true)
    await errorWrapper.get('[data-testid="plaza-retry-btn"]').trigger('click')
    expect(onRetry).toHaveBeenCalledTimes(1)
    errorWrapper.unmount()
  })
})
