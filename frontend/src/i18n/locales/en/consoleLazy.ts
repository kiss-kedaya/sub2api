import dashboard from './dashboard'
import misc from './misc'
import adminOverview from './admin/overview'
import adminUsage from './admin/usage'
import billing from './billing'
import deposit from './deposit'
import invoice from './invoice'
import tickets from './tickets'
import teams from './teams'
import batchImage from './batchImage'
import traffic from './traffic'
import connections from './connections'
import requestTiming from './requestTiming'

export default {
  ...dashboard,
  ...misc,
  admin: {
    ...adminOverview,
    // Shared with user UsageView, TrafficIdentityFilters, billingMode
    usage: adminUsage,
  },
  billing,
  ...deposit,
  invoice,
  ...tickets,
  teams,
  ...batchImage,
  traffic,
  connections,
  requestTiming,
}
