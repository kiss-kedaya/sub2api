import { describe, expect, it } from 'vitest'
import { readMiniMaxH3Price, writeMiniMaxH3Price } from '../miniMaxH3Pricing'

describe('MiniMax-H3 pricing', () => {
  it('preserves other provider prices and permits only one H3 tariff', () => {
    const prices = { 'grok-imagine-video': { '720p': 0.2 }, 'minimax-h3': { per_second: 0.02 } }
    const settings = readMiniMaxH3Price(prices)
    expect(settings).toMatchObject({ enabled: true, mode: 'per_second', price: 0.02 })
    expect(writeMiniMaxH3Price(prices, { ...settings, mode: 'per_request', seconds: 5, price: 0.08 })).toEqual({
      'grok-imagine-video': { '720p': 0.2 }, 'minimax-h3': { request_5s: 0.08 }
    })
    expect(writeMiniMaxH3Price(prices, { ...settings, mode: 'per_request', seconds: 30, price: 0.5 })).toEqual({
      'grok-imagine-video': { '720p': 0.2 }, 'minimax-h3': { request_30s: 0.5 }
    })
    expect(writeMiniMaxH3Price(prices, { ...settings, mode: 'flat_per_request', price: 0.5 })).toEqual({
      'grok-imagine-video': { '720p': 0.2 }, 'minimax-h3': { per_request: 0.5 }
    })
    expect(readMiniMaxH3Price({ 'minimax-h3': { per_request: 0.5 } })).toMatchObject({
      enabled: true,
      mode: 'flat_per_request',
      price: 0.5
    })
    expect(readMiniMaxH3Price({ 'minimax-h3': { request_30s: 0.5 } })).toMatchObject({
      enabled: true,
      mode: 'per_request',
      seconds: 30,
      price: 0.5
    })
    expect(writeMiniMaxH3Price(prices, { ...settings, enabled: false })).toEqual({ 'grok-imagine-video': { '720p': 0.2 } })
  })
  it('does not silently turn an empty price into a free tariff', () => {
    const settings = readMiniMaxH3Price({})
    expect(settings.enabled).toBe(false)
    expect(settings.price).toBe(null)
    expect(writeMiniMaxH3Price({}, { ...settings, enabled: true })['minimax-h3']).toEqual({ per_second: null })
  })

  it('preserves API-configured resolution tiers (480p/768p/1080p) when editing or toggling H3 pricing (#1507)', () => {
    const prices = {
      'grok-imagine-video': { '720p': 0.2 },
      'minimax-h3': { '480p': 0.01, '768p': 0.02, '1080p': 0.05, per_second: 0.03 }
    }
    const settings = readMiniMaxH3Price(prices)
    expect(settings).toMatchObject({ enabled: true, mode: 'per_second', price: 0.03 })

    // Updating scalar fallback keeps all resolution tiers intact.
    expect(writeMiniMaxH3Price(prices, { ...settings, price: 0.04 })).toEqual({
      'grok-imagine-video': { '720p': 0.2 },
      'minimax-h3': { '480p': 0.01, '768p': 0.02, '1080p': 0.05, per_second: 0.04 }
    })

    // Disabling scalar toggle keeps resolution tiers instead of deleting them.
    expect(writeMiniMaxH3Price(prices, { ...settings, enabled: false })).toEqual({
      'grok-imagine-video': { '720p': 0.2 },
      'minimax-h3': { '480p': 0.01, '768p': 0.02, '1080p': 0.05 }
    })

    // Resolution-only tariff survives enabling and setting a fallback tariff.
    const resOnly = { 'minimax-h3': { '480p': 0.01, '768p': 0.02, '1080p': 0.05 } }
    const resSettings = readMiniMaxH3Price(resOnly)
    expect(resSettings.enabled).toBe(false)
    expect(writeMiniMaxH3Price(resOnly, { ...resSettings, enabled: true, mode: 'per_second', price: 0.025 })).toEqual({
      'minimax-h3': { '480p': 0.01, '768p': 0.02, '1080p': 0.05, per_second: 0.025 }
    })
  })

  it('preserves untouched sibling scalar tariffs alongside resolution tiers when editing multi-scalar H3 pricing', () => {
    const prices = {
      'minimax-h3': {
        request_5s: 0,
        request_10s: 0.25,
        per_second: 0.03,
        '768p': 0.02
      }
    }
    const settings = readMiniMaxH3Price(prices)
    expect(settings).toMatchObject({
      enabled: true,
      mode: 'per_second',
      price: 0.03,
      sourceKey: 'per_second'
    })

    // Editing per_second preserves request_5s, request_10s, and 768p.
    expect(writeMiniMaxH3Price(prices, { ...settings, price: 0.04 })).toEqual({
      'minimax-h3': {
        request_5s: 0,
        request_10s: 0.25,
        per_second: 0.04,
        '768p': 0.02
      }
    })

    // Toggling off removes only the active scalar key without wiping sibling scalars or resolution tiers.
    expect(writeMiniMaxH3Price(prices, { ...settings, enabled: false })).toEqual({
      'minimax-h3': {
        request_5s: 0,
        request_10s: 0.25,
        '768p': 0.02
      }
    })
  })
})
