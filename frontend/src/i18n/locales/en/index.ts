import adminAccessKeys from './adminAccessKeys'
import opsCenter from './opsCenter'
import upstreamChannels from './upstreamChannels'
import landing from './landing'
import setup from './setup'
import common from './common'
import onboardingAdmin from './onboardingAdmin'
import dashboard from './dashboard'
import channelMonitorV2 from './channelMonitorV2'
import channelMonitorV3 from './channelMonitorV3'
import vendorStatus from './vendorStatus'
import groupSignals from './groupSignals'
import batchImage from './batchImage'
import tickets from './tickets'
import admin from './admin'
import misc from './misc'
import deposit from './deposit'
import docs from './docs'
import connectHub from './connectHub'
import billing from './billing'
import connections from './connections'
import requestTiming from './requestTiming'
import traffic from './traffic'
import subsiteAdmin from './subsiteAdmin'
import subsiteApply from './subsiteApply'
import payoutWithdrawals from './payoutWithdrawals'
import partnerAffiliateBanner from './partnerAffiliateBanner'
import teams from './teams'
import invoice from './invoice'
import ipAudit from '@/features/ip-audit/locale.en'
import {en as moderationCategories} from '@/features/ip-risk/moderationCategories.locale'

import accountOps from '@/components/admin/operations/accountOps.en'
import channelOps from '@/components/admin/operations/channelOps.en'

import { opsAutomationMessages } from '@/components/admin/operations/opsAutomationMessages'

import { serverlessMessages } from '@/components/admin/operations/serverlessMessages'

export default {
 serverless: serverlessMessages.en.serverless,
  opsAutomation: opsAutomationMessages.en.opsAutomation,
  accountOps, channelOps, opsCenter, upstreamChannels,
  qualityOps: { refresh: 'Refresh', accounts: 'Accounts', loadMore: 'Load more' },
  adminAccessKeys,
  ...landing,
  ...setup,
  ...common,
  ...dashboard,
  ...channelMonitorV2,
  ...channelMonitorV3,
  ...vendorStatus,
  ...groupSignals,
  ...batchImage,
  ...tickets,
  admin,
  ...misc,
  onboarding: {
    ...misc.onboarding,
    admin: onboardingAdmin,
  },
  ...deposit,
  ...docs,
  ...payoutWithdrawals,
  connectHub,
  partnerAffiliateBanner,
  billing,
  connections,requestTiming,traffic,subsiteAdmin,subsiteApply,teams,invoice,ipAudit,moderationCategories,
}
