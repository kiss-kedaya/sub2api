import adminAccessKeys from './adminAccessKeys'
import adminCompliance from './adminCompliance'
import onboardingAdmin from './onboardingAdmin'
import opsCenter from './opsCenter'
import upstreamChannels from './upstreamChannels'
import overview from './admin/overview'
import channels from './admin/channels'
import accounts from './admin/accounts'
import resources from './admin/resources'
import ops from './admin/ops'
import settings from './admin/settings'
import audit from './admin/audit'
import promptAudit from './admin/promptAudit'
import plugins from './admin/plugins'
import crypto from './admin/crypto'
import subsites from './admin/subsites'
import adminTeams from './admin/teams'
import upstreamMonitor from './admin/upstreamMonitor'
import groupCacheTest from './admin/groupCacheTest'
import requestCapture from './admin/requestCapture'
import timer from '@/components/account/schedulableTimer.en'
import ipRisk from '@/features/ip-risk/locale.en'
import ipAudit from '@/features/ip-audit/locale.en'
import { en as moderationCategories } from '@/features/ip-risk/moderationCategories.locale'
import accountOps from '@/components/admin/operations/accountOps.en'
import channelOps from '@/components/admin/operations/channelOps.en'
import { opsAutomationMessages } from '@/components/admin/operations/opsAutomationMessages'
import { serverlessMessages } from '@/components/admin/operations/serverlessMessages'

export default {
  ...adminCompliance,
  onboarding: {
    admin: onboardingAdmin,
  },
  serverless: serverlessMessages.en.serverless,
  opsAutomation: opsAutomationMessages.en.opsAutomation,
  accountOps,
  channelOps,
  opsCenter,
  upstreamChannels,
  qualityOps: { refresh: 'Refresh', accounts: 'Accounts', loadMore: 'Load more' },
  adminAccessKeys,
  ipAudit,
  moderationCategories,
  admin: {
    ...overview,
    ...channels,
    ...accounts,
    ...resources,
    ...ops,
    ...settings,
    ...audit,
    ...promptAudit,
    ...plugins,
    ...crypto,
    ...subsites,
    ...adminTeams,
    ...upstreamMonitor,
    ...groupCacheTest,
    ...requestCapture,
    accounts: {
      ...accounts.accounts,
      timer,
    },
    settings: {
      ...settings.settings,
      ipRisk,
    },
  },
}
