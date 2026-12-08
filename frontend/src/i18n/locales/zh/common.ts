import commonPublic from './commonPublic'
import subsiteNav from './subsiteNav'
import adminCompliance from './adminCompliance'

export default {
  ...commonPublic,
  adminCompliance: adminCompliance.adminCompliance,
  legal: {
    ...commonPublic.legal,
    ...adminCompliance.legal,
  },
  nav: {
    ...commonPublic.nav,
    ...subsiteNav,
  },
}
