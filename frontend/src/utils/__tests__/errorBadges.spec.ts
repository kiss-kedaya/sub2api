import { describe, expect, it } from 'vitest'
import {
  formatErrorCategoryLabel,
  formatErrorMessageForStatus,
  formatErrorStatusLabel,
  isClientDisconnectedStatus,
} from '../errorBadges'
import zhDashboard from '@/i18n/locales/zh/dashboard'
import enDashboard from '@/i18n/locales/en/dashboard'
import zhTraffic from '@/i18n/locales/zh/traffic'
import enTraffic from '@/i18n/locales/en/traffic'
import zhMonitor from '@/i18n/locales/zh/channelMonitorV2'
import enMonitor from '@/i18n/locales/en/channelMonitorV2'

const t = (key: string) => key

describe('errorBadges 499 formatting', () => {
  it('identifies HTTP 499 as client-disconnected status', () => {
    expect(isClientDisconnectedStatus(499)).toBe(true)
    expect(isClientDisconnectedStatus(502)).toBe(false)
    expect(isClientDisconnectedStatus(null)).toBe(false)
    expect(isClientDisconnectedStatus(undefined)).toBe(false)
  })

  it('formats 499 status badge label while keeping other status codes numeric', () => {
    expect(formatErrorStatusLabel(499, t)).toBe('usage.errors.status499Badge')
    expect(formatErrorStatusLabel(502, t)).toBe('502')
    expect(formatErrorStatusLabel(0, t)).toBe('-')
    expect(formatErrorStatusLabel(null, t)).toBe('-')
  })

  it('maps 499 category label to client_disconnected instead of upstream/other', () => {
    expect(formatErrorCategoryLabel(499, 'upstream', t)).toBe('usage.errors.categories.client_disconnected')
    expect(formatErrorCategoryLabel(499, 'other', t)).toBe('usage.errors.categories.client_disconnected')
    expect(formatErrorCategoryLabel(502, 'upstream', t)).toBe('usage.errors.categories.upstream')
  })

  it('replaces empty or generic cancel messages on 499 while preserving specific messages', () => {
    expect(formatErrorMessageForStatus(499, '', t)).toBe('usage.errors.status499Label')
    expect(formatErrorMessageForStatus(499, '   ', t)).toBe('usage.errors.status499Label')
    expect(formatErrorMessageForStatus(499, 'context canceled', t)).toBe('usage.errors.status499Label')
    expect(formatErrorMessageForStatus(499, 'Post "https://example.invalid": context canceled', t)).toBe(
      'usage.errors.status499Label'
    )
    expect(formatErrorMessageForStatus(499, 'Client closed request', t)).toBe('usage.errors.status499Label')
    expect(formatErrorMessageForStatus(499, 'custom gateway policy note', t)).toBe('custom gateway policy note')
    expect(formatErrorMessageForStatus(502, '', t)).toBe('')
    expect(formatErrorMessageForStatus(502, 'context canceled', t)).toBe('context canceled')
  })

  it('provides user-facing zh and en copy for 499 across dashboard, traffic, and monitor locales', () => {
    expect(zhDashboard.usage.errors.status499Label).toBe('用户主动断开或用户网络问题')
    expect(zhDashboard.usage.errors.status499Badge).toContain('499')
    expect(zhDashboard.usage.errors.status499Badge).toContain('用户主动断开或用户网络问题')
    expect(zhDashboard.usage.errors.categories.client_disconnected).toBeTruthy()
    expect(zhTraffic.outcomes.canceled).toBe('用户主动断开或用户网络问题')
    expect(zhMonitor.channelMonitorV2.errorCategories.client_cancelled).toBe('用户主动断开或用户网络问题')

    expect(enDashboard.usage.errors.status499Label).toBeTruthy()
    expect(enDashboard.usage.errors.status499Badge).toContain('499')
    expect(enDashboard.usage.errors.categories.client_disconnected).toBeTruthy()
    expect(enTraffic.outcomes.canceled).toBeTruthy()
    expect(enMonitor.channelMonitorV2.errorCategories.client_cancelled).toBeTruthy()
  })
})
