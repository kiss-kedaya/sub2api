import { describe, expect, it, vi } from 'vitest'
import {
  ensureSubmittableAccountConcurrency,
  isSubmittableAccountConcurrency
} from '../accountConcurrency'

describe('account concurrency draft', () => {
  it('accepts values of at least 1 and rejects empty or sub-1 drafts', () => {
    expect(isSubmittableAccountConcurrency(10)).toBe(true)
    expect(isSubmittableAccountConcurrency(1)).toBe(true)
    expect(isSubmittableAccountConcurrency(1.5)).toBe(true)
    expect(isSubmittableAccountConcurrency(0)).toBe(false)
    expect(isSubmittableAccountConcurrency(-1)).toBe(false)
    expect(isSubmittableAccountConcurrency('')).toBe(false)
    expect(isSubmittableAccountConcurrency('50')).toBe(false)
    expect(isSubmittableAccountConcurrency(null)).toBe(false)
    expect(isSubmittableAccountConcurrency(Number.NaN)).toBe(false)
  })

  it('reports the input (raw element or component wrapper) instead of accepting an empty draft', () => {
    const input = document.createElement('input')
    input.type = 'number'
    input.min = '1'
    input.required = true
    input.value = ''
    const reportValidity = vi.spyOn(input, 'reportValidity').mockReturnValue(false)

    expect(ensureSubmittableAccountConcurrency('', input)).toBe(false)
    expect(reportValidity).toHaveBeenCalledTimes(1)
    expect(ensureSubmittableAccountConcurrency('', { inputRef: input })).toBe(false)
    expect(reportValidity).toHaveBeenCalledTimes(2)
    expect(ensureSubmittableAccountConcurrency(50, input)).toBe(true)
    expect(reportValidity).toHaveBeenCalledTimes(2)
  })
})
