import landing from './landing'
import commonPublic from './commonPublic'
import { authBindingsCoreMessages, authTotpMessages, errorMessages } from './authProfile'
import siteTheme from '@/components/admin/theme/siteTheme.en'

export default {
  ...landing,
  ...commonPublic,
  profile: {
    totp: authTotpMessages,
    authBindings: authBindingsCoreMessages,
  },
  errors: errorMessages,
  admin: {
    // Shared with user usage ModelDistributionChart
    redeem: {
      userPrefix: 'User #{id}',
    },
    // Shared with UserMenu and ConsoleNavigationSearch theme switcher
    settings: {
      siteTheme,
    },
  },
}
