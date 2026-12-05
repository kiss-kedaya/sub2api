import commonPublic from './commonPublic'
import subsiteNav from './subsiteNav'

export default {
  ...commonPublic,
  nav: {
    ...commonPublic.nav,
    ...subsiteNav,
  },
}
