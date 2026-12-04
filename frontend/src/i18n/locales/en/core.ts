import landing from './landing'
import common from './common'
import dashboard from './dashboard'
import channelMonitorV2 from './channelMonitorV2'
import channelMonitorV3 from './channelMonitorV3'
import vendorStatus from './vendorStatus'
import groupSignals from './groupSignals'
import batchImage from './batchImage'
import tickets from './tickets'
import adminOverview from './admin/overview'
import adminUsage from './admin/usage'
import siteTheme from '@/components/admin/theme/siteTheme.en'
import misc from './misc'
import deposit from './deposit'
import docs from './docs'
import connectHub from './connectHub'
import billing from './billing'
import connections from './connections'
import requestTiming from './requestTiming'
import traffic from './traffic'
import subsiteApply from './subsiteApply'
import teams from './teams'
import invoice from './invoice'

export default {
  ...landing,
  ...common,
  ...dashboard,
  ...channelMonitorV2,
  ...channelMonitorV3,
  ...vendorStatus,
  ...groupSignals,
  ...batchImage,
  ...tickets,
  admin: {
    ...adminOverview,
    // Shared with user UsageView, TrafficIdentityFilters, billingMode
    usage: adminUsage,
    // Shared with user usage ModelDistributionChart
    redeem: {
      userPrefix: 'User #{id}',
    },
    // Shared with UserMenu and ConsoleNavigationSearch theme switcher
    settings: {
      siteTheme,
    },
  },
  ...misc,
  ...deposit,
  ...docs,
  connectHub,
  billing,
  connections,
  requestTiming,
  traffic,
  subsiteApply,
  teams,
  invoice,
}
