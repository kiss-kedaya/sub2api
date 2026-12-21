import { beforeEach, describe, expect, it, vi } from 'vitest'

const { get, post } = vi.hoisted(() => ({
  get: vi.fn(),
  post: vi.fn(),
}))

vi.mock('@/api/client', () => ({
  apiClient: {
    get,
    post,
  },
}))

import { paymentAPI } from '@/api/payment'

describe('payment api', () => {
  beforeEach(() => {
    get.mockReset()
    post.mockReset()
    get.mockResolvedValue({ data: {} })
    post.mockResolvedValue({ data: {} })
  })

  it('keeps legacy public out_trade_no verification for upgrade compatibility', async () => {
    await paymentAPI.verifyOrderPublic('legacy-order-no')

    expect(post).toHaveBeenCalledWith('/payment/public/orders/verify', {
      out_trade_no: 'legacy-order-no',
    })
  })

  it('keeps signed public resume-token resolve endpoint', async () => {
    await paymentAPI.resolveOrderPublicByResumeToken('resume-token-123')

    expect(post).toHaveBeenCalledWith('/payment/public/orders/resolve', {
      resume_token: 'resume-token-123',
    })
  })

  it('posts user refund request and returns typed auto-refund outcome', async () => {
    const payload = {
      message: '已自动发起原路退款',
      auto_refund_status: 'refunded' as const,
      order_status: 'REFUNDED' as const,
      refund_amount: 50,
      balance_deducted: 50,
    }
    post.mockResolvedValueOnce({ data: payload })

    const res = await paymentAPI.requestRefund(72001, { reason: 'duplicate order' })

    expect(post).toHaveBeenCalledWith('/payment/orders/72001/refund-request', {
      reason: 'duplicate order',
    })
    expect(res.data).toEqual(payload)
  })
})
