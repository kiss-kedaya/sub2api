import channelMonitorV2 from './channelMonitorV2'
import channelMonitorV3 from './channelMonitorV3'
import vendorStatus from './vendorStatus'
import groupSignals from './groupSignals'

export default {
  ...channelMonitorV2,
  ...channelMonitorV3,
  ...vendorStatus,
  ...groupSignals,
}
