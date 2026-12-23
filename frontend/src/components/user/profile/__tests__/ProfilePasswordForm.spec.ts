import { mount } from '@vue/test-utils'
import { describe, expect, it, vi } from 'vitest'
import ProfilePasswordForm from '@/components/user/profile/ProfilePasswordForm.vue'

const { changePasswordMock, showSuccessMock, showErrorMock } = vi.hoisted(() => ({
  changePasswordMock: vi.fn(),
  showSuccessMock: vi.fn(),
  showErrorMock: vi.fn()
}))

vi.mock('@/api', () => ({
  userAPI: {
    changePassword: changePasswordMock
  }
}))

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({
    showSuccess: showSuccessMock,
    showError: showErrorMock
  })
}))

vi.mock('vue-i18n', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-i18n')>()
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string) => {
        const translations: Record<string, string> = {
          'profile.changePassword': 'Change Password',
          'profile.currentPassword': 'Current Password',
          'profile.newPassword': 'New Password',
          'profile.confirmNewPassword': 'Confirm New Password',
          'profile.passwordHint': 'Password must be at least 8 characters long',
          'profile.changingPassword': 'Changing...',
          'profile.changePasswordButton': 'Change Password',
          'profile.passwordsNotMatch': 'New passwords do not match',
          'profile.passwordTooShort': 'Password must be at least 8 characters long',
          'profile.passwordChangeSuccess': 'Password changed successfully',
          'profile.passwordChangeFailed': 'Failed to change password'
        }
        return translations[key] ?? key
      }
    })
  }
})

describe('ProfilePasswordForm', () => {
  it('shows field-level inline validation errors and toggles password visibility on all three inputs', async () => {
    const wrapper = mount(ProfilePasswordForm)

    expect(wrapper.get('#old_password').attributes('type')).toBe('password')
    expect(wrapper.get('#new_password').attributes('type')).toBe('password')
    expect(wrapper.get('#confirm_password').attributes('type')).toBe('password')

    await wrapper.get('[data-testid="toggle-old-password"]').trigger('click')
    await wrapper.get('[data-testid="toggle-new-password"]').trigger('click')
    await wrapper.get('[data-testid="toggle-confirm-password"]').trigger('click')
    expect(wrapper.get('#old_password').attributes('type')).toBe('text')
    expect(wrapper.get('#new_password').attributes('type')).toBe('text')
    expect(wrapper.get('#confirm_password').attributes('type')).toBe('text')

    await wrapper.get('#old_password').setValue('old-password')
    await wrapper.get('#new_password').setValue('new-password')
    await wrapper.get('#confirm_password').setValue('different-password')
    await wrapper.get('form').trigger('submit.prevent')

    expect(changePasswordMock).not.toHaveBeenCalled()
    expect(wrapper.get('[data-testid="confirm-password-error"]').text()).toContain('New passwords do not match')
    expect(wrapper.get('#confirm_password').attributes('aria-invalid')).toBe('true')
  })

  it.each([
    [{ status: 400, code: 'PASSWORD_INCORRECT', message: 'current password is incorrect' }, 'current password is incorrect'],
    [{ response: { data: { detail: 'backend failure' } } }, 'backend failure'],
    [{}, 'Failed to change password'],
  ])('shows API failure %j as persistent inline alert and toast', async (error, expectedMessage) => {
    changePasswordMock.mockRejectedValue(error)

    const wrapper = mount(ProfilePasswordForm)

    await wrapper.get('#old_password').setValue('old-password')
    await wrapper.get('#new_password').setValue('new-password')
    await wrapper.get('#confirm_password').setValue('new-password')
    await wrapper.get('form').trigger('submit.prevent')

    expect(changePasswordMock).toHaveBeenCalledWith('old-password', 'new-password')
    expect(showErrorMock).toHaveBeenLastCalledWith(expectedMessage)
    expect(wrapper.get('[data-testid="password-form-error"]').text()).toContain(expectedMessage)
  })
})
