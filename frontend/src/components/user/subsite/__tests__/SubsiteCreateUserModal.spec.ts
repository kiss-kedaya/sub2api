import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import SubsiteCreateUserModal from '../SubsiteCreateUserModal.vue'
import { StepUpCancelledError } from '@/composables/useStepUp'

const { createUserMock, showSuccessMock, showErrorMock, copyToClipboardMock } = vi.hoisted(() => ({
  createUserMock: vi.fn(),
  showSuccessMock: vi.fn(),
  showErrorMock: vi.fn(),
  copyToClipboardMock: vi.fn(),
}))

vi.mock('vue-i18n', () => ({
  useI18n: () => ({
    t: (key: string, params?: Record<string, unknown>) =>
      params ? `${key}:${JSON.stringify(params)}` : key,
  }),
}))

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({
    showSuccess: (...args: unknown[]) => showSuccessMock(...args),
    showError: (...args: unknown[]) => showErrorMock(...args),
  }),
}))

vi.mock('@/composables/useClipboard', () => ({
  useClipboard: () => ({
    copyToClipboard: (...args: unknown[]) => copyToClipboardMock(...args),
  }),
}))

vi.mock('@/api/subsiteAdmin', () => ({
  subsiteAdminAPI: {
    createUser: (...args: unknown[]) => createUserMock(...args),
  },
}))

function mountModal(props: { show: boolean; readOnly?: boolean } = { show: true }) {
  return mount(SubsiteCreateUserModal, {
    props,
    global: {
      stubs: {
        BaseDialog: {
          props: ['show', 'title'],
          emits: ['close'],
          template: '<div v-if="show"><slot /><slot name="footer" /></div>',
        },
        UForm: {
          emits: ['submit'],
          template: '<form :id="$attrs.id" @submit.prevent="$emit(\'submit\')"><slot /></form>',
        },
        UFormField: {
          props: ['label', 'help'],
          template: '<div><slot /></div>',
        },
        UInput: {
          props: ['modelValue', 'type', 'disabled', 'placeholder'],
          emits: ['update:modelValue'],
          template:
            '<input :type="type || \'text\'" :value="modelValue" :disabled="disabled" :data-testid="$attrs[\'data-testid\']" @input="$emit(\'update:modelValue\', $event.target.value)" />',
        },
        UButton: {
          props: ['label', 'disabled', 'loading', 'type', 'form'],
          emits: ['click'],
          template:
            '<button :type="type || \'button\'" :disabled="disabled" :data-testid="$attrs[\'data-testid\']" @click="$emit(\'click\', $event)">{{ label }}</button>',
        },
        UIcon: true,
      },
    },
  })
}

describe('SubsiteCreateUserModal', () => {
  beforeEach(() => {
    createUserMock.mockReset()
    showSuccessMock.mockReset()
    showErrorMock.mockReset()
    copyToClipboardMock.mockReset()
  })

  it('submits email, password, and optional username and emits created + close', async () => {
    const createdUser = {
      id: 42,
      email: 'member@example.com',
      username: 'Alice',
      status: 'active',
      balance: 0,
      total_spent: 0,
      total_recharged: 0,
      allowed_groups: null,
      created_at: '2026-12-14T00:00:00Z',
    }
    createUserMock.mockResolvedValueOnce(createdUser)

    const wrapper = mountModal()
    await wrapper.get('[data-testid="subsite-create-user-email"]').setValue('  member@example.com ')
    await wrapper.get('[data-testid="subsite-create-user-password"]').setValue('StrongPass!123')
    await wrapper.get('[data-testid="subsite-create-user-username"]').setValue('  Alice ')

    await wrapper.get('form').trigger('submit')
    await flushPromises()

    expect(createUserMock).toHaveBeenCalledWith({
      email: 'member@example.com',
      password: 'StrongPass!123',
      username: 'Alice',
    })
    expect(showSuccessMock).toHaveBeenCalledTimes(1)
    expect(wrapper.emitted('created')?.[0]?.[0]).toEqual(createdUser)
    expect(wrapper.emitted('close')).toHaveLength(1)
  })

  it('validates email format, password bounds, and username before calling API', async () => {
    const wrapper = mountModal()

    // Invalid email
    await wrapper.get('[data-testid="subsite-create-user-email"]').setValue('bad-email')
    await wrapper.get('[data-testid="subsite-create-user-password"]').setValue('StrongPass!123')
    await wrapper.get('form').trigger('submit')
    await flushPromises()
    expect(createUserMock).not.toHaveBeenCalled()
    expect(showErrorMock).toHaveBeenLastCalledWith('subsiteAdmin.users.createEmailInvalid')

    // Too-short password
    await wrapper.get('[data-testid="subsite-create-user-email"]').setValue('ok@example.com')
    await wrapper.get('[data-testid="subsite-create-user-password"]').setValue('short')
    await wrapper.get('form').trigger('submit')
    await flushPromises()
    expect(createUserMock).not.toHaveBeenCalled()
    expect(showErrorMock).toHaveBeenLastCalledWith('subsiteAdmin.users.createPasswordInvalid')

    // Over 72 bytes password
    await wrapper.get('[data-testid="subsite-create-user-password"]').setValue('a'.repeat(73))
    await wrapper.get('form').trigger('submit')
    await flushPromises()
    expect(createUserMock).not.toHaveBeenCalled()
    expect(showErrorMock).toHaveBeenLastCalledWith('subsiteAdmin.users.createPasswordInvalid')

    // Invalid username
    await wrapper.get('[data-testid="subsite-create-user-password"]').setValue('StrongPass!123')
    await wrapper.get('[data-testid="subsite-create-user-username"]').setValue('<script>x</script>')
    await wrapper.get('form').trigger('submit')
    await flushPromises()
    expect(createUserMock).not.toHaveBeenCalled()
    expect(showErrorMock).toHaveBeenLastCalledWith('subsiteAdmin.users.createUsernameInvalid')
  })

  it('generates, reveals, toggles, and copies passwords', async () => {
    const wrapper = mountModal()
    const pwdInput = wrapper.get('[data-testid="subsite-create-user-password"]')
    expect(pwdInput.attributes('type')).toBe('password')

    await wrapper.get('[data-testid="subsite-create-user-generate-password"]').trigger('click')
    const generated = (pwdInput.element as HTMLInputElement).value
    expect(generated).toHaveLength(16)
    expect(pwdInput.attributes('type')).toBe('text')

    await wrapper.get('[data-testid="subsite-create-user-copy-password"]').trigger('click')
    expect(copyToClipboardMock).toHaveBeenCalledWith(generated, 'subsiteAdmin.users.createPasswordCopied')

    await wrapper.get('[data-testid="subsite-create-user-toggle-password"]').trigger('click')
    expect(pwdInput.attributes('type')).toBe('password')
  })

  it('silently keeps modal open when 2FA step-up is cancelled and surfaces API errors otherwise', async () => {
    const wrapper = mountModal()
    await wrapper.get('[data-testid="subsite-create-user-email"]').setValue('dup@example.com')
    await wrapper.get('[data-testid="subsite-create-user-password"]').setValue('StrongPass!123')

    createUserMock.mockRejectedValueOnce(new StepUpCancelledError())
    await wrapper.get('form').trigger('submit')
    await flushPromises()
    expect(showErrorMock).not.toHaveBeenCalled()
    expect(wrapper.emitted('close')).toBeFalsy()

    createUserMock.mockRejectedValueOnce({
      response: { data: { reason: 'EMAIL_EXISTS', message: 'email already exists' } },
    })
    await wrapper.get('form').trigger('submit')
    await flushPromises()
    expect(showErrorMock).toHaveBeenCalledTimes(1)
    expect(wrapper.emitted('close')).toBeFalsy()
  })
})
