import { describe, it, expect, vi, beforeEach } from 'vitest'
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
})
