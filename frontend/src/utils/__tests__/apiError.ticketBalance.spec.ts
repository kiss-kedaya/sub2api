import { afterAll, beforeAll, describe, expect, it } from 'vitest'
import { i18n } from '@/i18n'
import zhTickets from '@/i18n/locales/zh/tickets'
import enTickets from '@/i18n/locales/en/tickets'
import {
  TICKET_DAILY_LIMIT,
  TICKET_MIN_BALANCE_REQUIRED,
  extractApiErrorCode,
  extractApiErrorMessage,
  extractApiErrorMetadata,
  extractI18nErrorMessage,
  formatTicketBalanceAmount,
  localizeTicketDailyLimitError,
  localizeTicketMinBalanceError,
  parseTicketBalanceNumber,
} from '../apiError'

const originalLocale = i18n.global.locale.value

beforeAll(() => {
  i18n.global.setLocaleMessage('zh', zhTickets)
  i18n.global.setLocaleMessage('en', enTickets)
})

afterAll(() => {
  i18n.global.locale.value = originalLocale
})

describe('TICKET_MIN_BALANCE_REQUIRED error localization', () => {
  it('formats numeric and string balance amounts cleanly without rounding up or leaking non-numeric strings', () => {
    expect(formatTicketBalanceAmount(20)).toBe('20')
    expect(formatTicketBalanceAmount('20')).toBe('20')
    expect(formatTicketBalanceAmount('20.00')).toBe('20')
    expect(formatTicketBalanceAmount('¥20.00')).toBe('20')
    expect(formatTicketBalanceAmount('￥20.50')).toBe('20.5')
    expect(formatTicketBalanceAmount('-¥5.25')).toBe('-5.25')
    expect(formatTicketBalanceAmount('¥-5.25')).toBe('-5.25')
    expect(formatTicketBalanceAmount(19.99)).toBe('19.99')
    // Sub-cent values must truncate toward zero instead of rounding up to 20
    expect(formatTicketBalanceAmount(19.999)).toBe('19.99')
    expect(formatTicketBalanceAmount(19.996)).toBe('19.99')
    expect(formatTicketBalanceAmount(19.99999999)).toBe('19.99')
    expect(formatTicketBalanceAmount('19.999')).toBe('19.99')
    // Avoid IEEE-754 Math.trunc(1.15 * 100) === 114 drift
    expect(formatTicketBalanceAmount(1.15)).toBe('1.15')
    expect(formatTicketBalanceAmount(0)).toBe('0')
    expect(formatTicketBalanceAmount(-0)).toBe('0')
    expect(formatTicketBalanceAmount(-0.004)).toBe('0')
    expect(formatTicketBalanceAmount(-3.5)).toBe('-3.5')
    expect(formatTicketBalanceAmount('')).toBe('')
    expect(formatTicketBalanceAmount('   ')).toBe('')
    expect(formatTicketBalanceAmount('invalid')).toBe('')
    expect(formatTicketBalanceAmount('NaN')).toBe('')
    expect(formatTicketBalanceAmount('Infinity')).toBe('')
    expect(formatTicketBalanceAmount('20 RMB')).toBe('')
    expect(formatTicketBalanceAmount('<script>')).toBe('')
    expect(formatTicketBalanceAmount(null)).toBe('')
    expect(formatTicketBalanceAmount(undefined)).toBe('')
    expect(formatTicketBalanceAmount(Number.NaN)).toBe('')
    expect(parseTicketBalanceNumber('¥19.99')).toBe(19.99)
    expect(parseTicketBalanceNumber('invalid')).toBeNull()
  })

  it('extracts reason and metadata from both interceptor and raw axios error shapes', () => {
    const rawAxiosErr = {
      response: {
        data: {
          code: 403,
          reason: TICKET_MIN_BALANCE_REQUIRED,
          message: 'raw backend text',
          metadata: { min_balance: '20.00', current_balance: '5.50' },
        },
      },
    }
    expect(extractApiErrorCode(rawAxiosErr)).toBe(TICKET_MIN_BALANCE_REQUIRED)
    expect(extractApiErrorMetadata(rawAxiosErr)).toEqual({
      min_balance: '20.00',
      current_balance: '5.50',
    })
  })

  it.each([
    ['zh', '账户余额满 20 元才可发起工单，请先充值后再提交'],
    ['en', 'A minimum balance of ¥20 is required to create a support ticket. Please top up first.'],
  ] as const)('localizes %s copy via both global and i18n mappers with metadata', (lang, expected) => {
    i18n.global.locale.value = lang
    const err = {
      status: 403,
      code: 403,
      reason: TICKET_MIN_BALANCE_REQUIRED,
      message: 'balance below minimum ticket threshold',
      metadata: { min_balance: '20.00', current_balance: '5.50' },
    }
    const rawAxiosErr = {
      response: {
        data: {
          code: 403,
          reason: TICKET_MIN_BALANCE_REQUIRED,
          message: 'balance below minimum ticket threshold',
          metadata: { min_balance: '20', current_balance: '5' },
        },
      },
    }

    expect(localizeTicketMinBalanceError(err)).toBe(expected)
    expect(extractApiErrorMessage(err, 'fallback')).toBe(expected)
    expect(extractApiErrorMessage(rawAxiosErr, 'fallback')).toBe(expected)
    expect(extractI18nErrorMessage(err, (k) => k, 'tickets.errors', 'fallback')).toBe(expected)
    expect(extractI18nErrorMessage(err, (k) => k, 'common.errors', 'fallback')).toBe(expected)
    expect(extractApiErrorMessage(err, 'fallback')).not.toBe('balance below minimum ticket threshold')
  })

  it.each([
    ['zh', zhTickets.tickets.errors.TICKET_MIN_BALANCE_REQUIRED_FALLBACK],
    ['en', enTickets.tickets.errors.TICKET_MIN_BALANCE_REQUIRED_FALLBACK],
  ] as const)('uses %s fallback copy without leaking raw placeholders when min_balance metadata is missing or invalid', (lang, expected) => {
    i18n.global.locale.value = lang
    for (const metadata of [undefined, {}, { min_balance: '' }, { min_balance: '0' }, { min_balance: '-5' }, { min_balance: 'invalid' }]) {
      const err = {
        status: 403,
        reason: TICKET_MIN_BALANCE_REQUIRED,
        message: 'raw english text',
        metadata,
      }
      const message = extractApiErrorMessage(err, 'fallback')
      expect(message).toBe(expected)
      expect(message).not.toContain('{min_balance}')
      expect(message).not.toContain('{amount}')
    }
  })

  it.each([
    ['zh', '今日新建工单已达上限（每日最多 3 条），请在北京时间明天零点后再新建；已有工单可继续回复'],
    ['en', 'Daily new ticket limit reached (up to 3 per day). Try again after midnight (UTC+8) or reply to an existing ticket.'],
  ] as const)('localizes %s TICKET_DAILY_LIMIT with custom daily_limit metadata (#1231)', (lang, expected) => {
    i18n.global.locale.value = lang
    const err = {
      status: 409,
      code: 409,
      reason: TICKET_DAILY_LIMIT,
      message: 'raw backend text',
      metadata: { daily_limit: '3', today_created: '3' },
    }
    expect(localizeTicketDailyLimitError(err)).toBe(expected)
    expect(extractApiErrorMessage(err, 'fallback')).toBe(expected)
  })
})
