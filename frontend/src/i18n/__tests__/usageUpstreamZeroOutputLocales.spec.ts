import { describe, expect, it } from 'vitest'

import en from '../locales/en'
import zh from '../locales/zh'

describe('usage upstream zero output request type locale keys', () => {
  it('labels the upstream zero output request type in zh and en', () => {
    expect(zh.usage.upstreamZeroOutput).toBe('上游零输出')
    expect(en.usage.upstreamZeroOutput).toBe('Upstream zero output')
  })
})
