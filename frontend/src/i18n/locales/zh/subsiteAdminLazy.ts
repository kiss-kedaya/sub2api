import subsiteAdmin from './subsiteAdmin'
import channels from './admin/channels'
import accounts from './admin/accounts'
import upstreamChannels from './upstreamChannels'

export default {
  subsiteAdmin,
  upstreamChannels,
  admin: {
    ...channels,
    ...accounts,
  },
}
