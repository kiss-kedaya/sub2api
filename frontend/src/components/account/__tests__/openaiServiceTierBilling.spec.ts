import { describe, expect, it } from 'vitest'
import { isCustomOpenAIBaseUrl } from '../openaiServiceTierBilling'

describe('openaiServiceTierBilling', () => {
  it.each([
    [undefined, false],
    [null, false],
    ['', false],
    ['   ', false],
    ['https://api.openai.com', false],
    ['https://api.openai.com/v1', false],
    ['https://API.OPENAI.COM./v1', false],
    ['https://api.openai.com:443/v1', false],
    ['http://127.0.0.1:8080', true],
    ['http://[::1]:8080/v1', true],
    ['http://localhost:8080/v1', true],
    ['https://codex-relay.example.com/v1', true],
    ['https://', false],
    ['not-a-url', false],
    ['ftp://relay.example.com', false]
  ])('isCustomOpenAIBaseUrl(%j) === %s', (input, want) => {
    expect(isCustomOpenAIBaseUrl(input)).toBe(want)
  })
})
