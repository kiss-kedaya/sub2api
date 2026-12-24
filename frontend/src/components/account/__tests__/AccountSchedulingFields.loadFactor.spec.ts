import { describe, expect, it, vi } from 'vitest'
import { defineComponent, ref } from 'vue'
import { mount } from '@vue/test-utils'
import AccountSchedulingFields from '../sections/AccountSchedulingFields.vue'

vi.mock('vue-i18n', () => ({
  useI18n: () => ({
    t: (key: string) => key,
  }),
}))

function mountSchedulingHost(initialLoadFactor: number | null = null, concurrency = 5) {
  const Host = defineComponent({
    components: { AccountSchedulingFields },
    setup() {
      const conc = ref(concurrency)
      const loadFactor = ref<number | null>(initialLoadFactor)
      const priority = ref(50)
      const rateMultiplierInput = ref('1')
      const expiresAtInput = ref('')
      return { conc, loadFactor, priority, rateMultiplierInput, expiresAtInput }
    },
    template: `
      <AccountSchedulingFields
        mode="edit"
        :show-rate-sync="false"
        :rate-multiplier-disabled="false"
        rate-multiplier-error=""
        :upstream-billing-rate-sync-enabled="false"
        browser-time-zone="UTC"
        v-model:concurrency="conc"
        v-model:load-factor="loadFactor"
        v-model:priority="priority"
        v-model:rate-multiplier-input="rateMultiplierInput"
        v-model:expires-at-input="expiresAtInput"
      />
    `,
  })
  return mount(Host)
}

describe('AccountSchedulingFields load_factor input', () => {
  it('preserves positive digits typed from null and normalizes empty or <=0 back to null', async () => {
    const wrapper = mountSchedulingHost(null, 5)
    const input = wrapper.get<HTMLInputElement>('[data-testid="account-load-factor-input"]')

    expect(input.element.value).toBe('')
    expect(input.attributes('placeholder')).toBe('5')

    // Typing from null must not be wiped back to null by native @input ordering.
    await input.setValue('2')
    expect((wrapper.vm as any).loadFactor).toBe(2)
    expect(input.element.value).toBe('2')

    await input.setValue('20')
    expect((wrapper.vm as any).loadFactor).toBe(20)
    expect(input.element.value).toBe('20')

    // Clearing to empty normalizes cleanly to null (not empty string).
    await input.setValue('')
    expect((wrapper.vm as any).loadFactor).toBeNull()
    expect(input.element.value).toBe('')

    // Typing 0 from null stays null and clears DOM input so min="1" validity stays green.
    await input.setValue('0')
    expect((wrapper.vm as any).loadFactor).toBeNull()
    expect(input.element.value).toBe('')
    expect(input.element.checkValidity()).toBe(true)

    // Typing a positive number after 0 works cleanly.
    await input.setValue('12')
    expect((wrapper.vm as any).loadFactor).toBe(12)

    // Replacing positive value with negative normalizes cleanly to null.
    await input.setValue('-4')
    expect((wrapper.vm as any).loadFactor).toBeNull()
    expect(input.element.value).toBe('')

    wrapper.unmount()
  })
})
