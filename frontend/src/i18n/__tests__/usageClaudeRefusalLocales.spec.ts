import { describe, expect, it } from 'vitest'

import en from '../locales/en'
import zh from '../locales/zh'

describe('usage policy refusal request type locale keys', () => {
  it('labels the cross-platform policy refusal request type neutrally in zh and en', () => {
    expect(zh.usage.claudeRefusal).toBe('合规拒答')
    expect(en.usage.claudeRefusal).toBe('Policy refusal')
  })
})
