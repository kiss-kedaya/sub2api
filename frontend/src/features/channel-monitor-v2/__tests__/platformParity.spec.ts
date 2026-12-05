import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { describe, expect, it, vi } from 'vitest'
import { PROVIDERS } from '@/constants/channelMonitor'
import { CONCRETE_PLATFORM_OPTIONS } from '@/constants/platforms'
import zhDashboard from '@/i18n/locales/zh/dashboard'
import enDashboard from '@/i18n/locales/en/dashboard'

vi.mock('vue-i18n', () => ({
  useI18n: () => ({ t: (key: string) => key }),
}))

import { providerGradient, useChannelMonitorFormat } from '@/composables/useChannelMonitorFormat'

const srcRoot = resolve(__dirname, '../../..')
const readSrc = (rel: string) => readFileSync(resolve(srcRoot, rel), 'utf8')

describe('channel monitor platform parity guard', () => {
  it('covers every monitor Provider in i18n, badges, gradients, icons, bell tones, and V1 tints', () => {
    const { providerBadgeClass } = useChannelMonitorFormat()
    const neutralBadge = providerBadgeClass('__unknown_platform__')
    const defaultGradient = providerGradient('__unknown_platform__')

    const bellSource = readSrc('components/user/monitor/GroupWatchBellButton.vue')
    const iconSource = readSrc('components/user/monitor/ProviderIcon.vue')
    const cardSource = readSrc('components/user/monitor/MonitorCard.vue')

    const zhProviders = zhDashboard.monitorCommon.providers as Record<string, string>
    const enProviders = enDashboard.monitorCommon.providers as Record<string, string>

    for (const provider of PROVIDERS) {
      expect(zhProviders[provider], `zh monitorCommon.providers.${provider}`).toBeTruthy()
      expect(enProviders[provider], `en monitorCommon.providers.${provider}`).toBeTruthy()
      expect(providerBadgeClass(provider), `providerBadgeClass(${provider})`).not.toBe(neutralBadge)
      expect(providerGradient(provider), `providerGradient(${provider})`).not.toBe(defaultGradient)
      expect(iconSource, `ProviderIcon.vue entry for ${provider}`).toMatch(new RegExp(`\\b${provider}:\\s*\\{`))
      expect(bellSource, `GroupWatchBellButton.vue KNOWN_PLATFORMS for ${provider}`).toContain(`'${provider}'`)
      expect(bellSource, `GroupWatchBellButton.vue tone class for ${provider}`).toContain(`.is-tone-${provider}`)
      expect(cardSource, `MonitorCard.vue PROVIDER_TINT for ${provider}`).toMatch(new RegExp(`\\b${provider}:\\s*'`))
    }
  })

  it('derives MonitorSettingsPanel labels and UpstreamMonitorView platform filters from canonical platform options', () => {
    const settingsSource = readSrc('features/channel-monitor-v2/MonitorSettingsPanel.vue')
    const upstreamSource = readSrc('views/admin/UpstreamMonitorView.vue')
    expect(settingsSource).toContain('GROUP_PLATFORM_OPTIONS')
    expect(upstreamSource).toContain('CONCRETE_PLATFORM_OPTIONS')

    const { providerLabel } = useChannelMonitorFormat()
    for (const option of CONCRETE_PLATFORM_OPTIONS) {
      expect(providerLabel(option.value)).toBeTruthy()
    }
  })
})
