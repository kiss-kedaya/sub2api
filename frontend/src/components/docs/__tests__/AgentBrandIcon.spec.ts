import { mount } from '@vue/test-utils'
import { describe, expect, it } from 'vitest'
import AgentBrandIcon from '../AgentBrandIcon.vue'

const MONOCHROME_BRAND_CASES = [
  { iconKey: 'ccswitch', canonical: 'ccswitch', minPaths: 7, platform: undefined },
  { iconKey: 'cc-switch', canonical: 'ccswitch', minPaths: 7, platform: undefined },
  { iconKey: 'magpie', canonical: 'magpie', minPaths: 1, platform: undefined },
  { iconKey: 'claude-code', canonical: 'anthropic', minPaths: 1, platform: 'anthropic' as const },
  { iconKey: 'anthropic', canonical: 'anthropic', minPaths: 1, platform: 'anthropic' as const },
  { iconKey: 'codex', canonical: 'openai', minPaths: 1, platform: 'openai' as const },
  { iconKey: 'openai', canonical: 'openai', minPaths: 1, platform: 'openai' as const },
  { iconKey: 'deepseek-harness', canonical: 'deepseek-harness', minPaths: 1, platform: 'deepseek' as const },
  { iconKey: 'dsh', canonical: 'deepseek-harness', minPaths: 1, platform: undefined },
  { iconKey: 'pi', canonical: 'pi', minPaths: 3, platform: undefined },
]

describe('AgentBrandIcon', () => {
  it.each(MONOCHROME_BRAND_CASES)(
    'renders the real official monochrome SVG for $iconKey even when platform=$platform is passed',
    ({ iconKey, canonical, minPaths, platform }) => {
      const wrapper = mount(AgentBrandIcon, {
        props: { iconKey, platform, size: 'md' },
      })

      const svg = wrapper.find('svg')
      expect(svg.exists()).toBe(true)
      expect(svg.attributes('data-brand-icon')).toBe(canonical)
      expect(svg.findAll('path').length).toBeGreaterThanOrEqual(minPaths)

      // Strict monochrome black/white/gray invariant: zero colored fills, gradients, or chromatic Tailwind classes
      const html = wrapper.html()
      expect(html).not.toMatch(/#[0-9a-fA-F]{3,8}/)
      expect(html).not.toContain('linearGradient')
      expect(html).not.toContain('platform-icon--')
      expect(svg.classes()).toContain('text-highlighted')
      expect(svg.classes().join(' ')).not.toMatch(/\btext-(sky|indigo|blue|emerald|rose|violet|amber|orange|green)-/)
    },
  )

  it('inherits size and color classes when used in sidebar or search slots', () => {
    const wrapper = mount(AgentBrandIcon, {
      props: { iconKey: 'ccswitch', size: 'inherit', inheritColor: true },
      attrs: { class: 'size-5 text-dimmed', 'data-slot': 'linkLeadingIcon' },
    })

    const svg = wrapper.get('svg')
    expect(svg.attributes('data-slot')).toBe('linkLeadingIcon')
    expect(svg.classes()).toContain('shrink-0')
    expect(svg.classes()).toContain('size-5')
    expect(svg.classes()).toContain('text-dimmed')
    expect(svg.classes()).not.toContain('text-highlighted')
    expect(svg.classes()).not.toContain('h-5')
    expect(svg.classes()).not.toContain('w-5')
  })

  it('keeps non-target platform icons delegated to PlatformIcon', () => {
    const wrapper = mount(AgentBrandIcon, {
      props: { iconKey: 'gemini', platform: 'gemini', size: 'md' },
    })
    const svg = wrapper.get('svg')
    expect(svg.classes()).toContain('platform-icon--gemini')
  })
})
