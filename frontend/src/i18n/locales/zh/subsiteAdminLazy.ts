import subsiteAdmin from './subsiteAdmin'
import subsiteApply from './subsiteApply'
import channels from './admin/channels'
import accounts from './admin/accounts'
import upstreamChannels from './upstreamChannels'

export default {
  subsiteAdmin,
  subsiteApply,
  upstreamChannels,
  admin: {
    ...channels,
    ...accounts,
  },
}
