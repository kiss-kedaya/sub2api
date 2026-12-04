import { describe, expect, it } from 'vitest'
import {
  LEGACY_RECHARGE_CENTER_MENU_ID,
  isEmbeddableRechargeCenterUrl,
  resolveRechargeCenterItems,
} from '../rechargeCenter'

describe('rechargeCenter utils', () => {
  it('validates embeddable http(s) URLs and rejects unsafe schemes or control characters', () => {
    for (const ok of [
      'https://shop.example.test/pay',
      'http://shop.example.test/pay',
      '/checkout',
      '//shop.example.test/checkout',
    ]) {
      expect(isEmbeddableRechargeCenterUrl(ok, 'https://console.example.test/purchase')).toBe(true)
    }

    for (const bad of [
      '',
      '   ',
      'md:guide',
      'javascript:alert(1)',
      'data:text/html,hi',
      'file:///etc/passwd',
      'https://',
      'https://shop.example.test/pay\\evil',
      'https://shop.example.test/\npay',
    ]) {
      expect(isEmbeddableRechargeCenterUrl(bad, 'https://console.example.test/purchase')).toBe(false)
    }
  })

  it('keeps legacy menu ID authoritative even when other menus exist or its URL is invalid', () => {
    const resolved = resolveRechargeCenterItems([
      { id: 'c30d923cb086202b', label: '充值中心', url: 'https://shop-a.example.test', visibility: 'user', sort_order: 0 },
      { id: LEGACY_RECHARGE_CENTER_MENU_ID, label: 'Legacy', url: 'javascript:alert(1)', visibility: 'user', sort_order: 5 },
    ])
    expect(resolved).toHaveLength(1)
    expect(resolved[0].id).toBe(LEGACY_RECHARGE_CENTER_MENU_ID)
  })

  it('resolves non-legacy recharge/card-shop custom menus sorted by sort_order and ignores admin or markdown items', () => {
    const resolved = resolveRechargeCenterItems([
      { id: 'docs', label: '帮助文档', url: 'https://docs.example.test', visibility: 'user', sort_order: 0 },
      { id: 'md-pay', label: '充值说明', url: 'md:recharge-guide', visibility: 'user', sort_order: 0 },
      { id: 'admin-pay', label: '后台充值', url: 'https://admin-pay.example.test', visibility: 'admin', sort_order: 0 },
      { id: 'shop-2', label: '支付宝和微信充值入口', url: 'https://shop-b.example.test', visibility: 'user', sort_order: 2 },
      { id: 'shop-1', label: '充值中心（100以上免手续费）', url: 'https://shop-a.example.test', visibility: 'user', sort_order: 1 },
    ])
    expect(resolved.map(item => item.id)).toEqual(['shop-1', 'shop-2'])
  })

  it('falls back to the first valid user http(s) custom menu when no label matches recharge keywords', () => {
    const resolved = resolveRechargeCenterItems([
      { id: 'md-1', label: 'Markdown', url: 'md:intro', visibility: 'user', sort_order: 0 },
      { id: 'store-b', label: 'Official Store B', url: 'https://store-b.example.test', visibility: 'user', sort_order: 2 },
      { id: 'store-a', label: 'Official Store A', url: 'https://store-a.example.test', visibility: 'user', sort_order: 1 },
    ])
    expect(resolved.map(item => item.id)).toEqual(['store-a'])
  })
})
