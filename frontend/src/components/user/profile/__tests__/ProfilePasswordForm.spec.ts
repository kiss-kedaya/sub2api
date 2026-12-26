import { mount } from '@vue/test-utils'
import { describe, expect, it, vi } from 'vitest'
import ProfilePasswordForm from '@/components/user/profile/ProfilePasswordForm.vue'

const {
  changePasswordMock,
  sendPasswordEmailCodeMock,
  setPasswordByEmailMock,
  showSuccessMock,
  showErrorMock
} = vi.hoisted(() => ({
  changePasswordMock: vi.fn(),
  sendPasswordEmailCodeMock: vi.fn(),
  setPasswordByEmailMock: vi.fn(),
  showSuccessMock: vi.fn(),
  showErrorMock: vi.fn()
}))

vi.mock('@/api', () => ({
  userAPI: {
    changePassword: changePasswordMock,
    sendPasswordEmailCode: sendPasswordEmailCodeMock,
    setPasswordByEmail: setPasswordByEmailMock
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

  it('hides email-code mode tabs by default and enables OAuth email-OTP password setup when eligible', async () => {
    const regular = mount(ProfilePasswordForm)
    expect(regular.find('[data-testid="password-mode-tabs"]').exists()).toBe(false)

    sendPasswordEmailCodeMock.mockResolvedValueOnce({
      email_masked: 'o***h@gmail.com',
      expires_in_minutes: 15,
      cooldown_seconds: 60
    })
    setPasswordByEmailMock.mockResolvedValueOnce({ message: 'ok' })

    const oauth = mount(ProfilePasswordForm, {
      props: {
        emailPasswordResetEligible: true,
        userEmail: 'oauth@gmail.com'
      }
    })
    expect(oauth.find('[data-testid="password-mode-tabs"]').exists()).toBe(true)

    await oauth.get('[data-testid="password-mode-tab-email"]').trigger('click')
    expect(oauth.find('[data-testid="email-password-form"]').exists()).toBe(true)

    await oauth.get('[data-testid="send-password-email-code-btn"]').trigger('click')
    expect(sendPasswordEmailCodeMock).toHaveBeenCalledTimes(1)

    await oauth.get('#email_verify_code').setValue('123456')
    await oauth.get('#email_new_password').setValue('NewOAuthPass!1')
    await oauth.get('#email_confirm_password').setValue('NewOAuthPass!1')
    await oauth.get('[data-testid="email-password-form"]').trigger('submit.prevent')

    expect(setPasswordByEmailMock).toHaveBeenCalledWith('123456', 'NewOAuthPass!1')
    oauth.unmount()
  })
})
