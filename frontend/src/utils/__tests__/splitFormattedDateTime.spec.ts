import { describe, expect, it } from 'vitest'
import { splitFormattedDateTime } from '../format'

describe('splitFormattedDateTime', () => {
  it('splits space-separated zh/ISO date-time strings into date and time', () => {
    expect(splitFormattedDateTime('2026/12/30 14:25:09')).toEqual({
      date: '2026/12/30',
      time: '14:25:09',
    })
    expect(splitFormattedDateTime('2026-12-30 09:05')).toEqual({
      date: '2026-12-30',
      time: '09:05',
    })
  })

  it('splits comma-space-separated en-US locale date-time strings', () => {
    expect(splitFormattedDateTime('12/30/2026, 14:25:09')).toEqual({
      date: '12/30/2026',
      time: '14:25:09',
    })
    expect(splitFormattedDateTime('12/30/2026, 2:25:09 PM')).toEqual({
      date: '12/30/2026',
      time: '2:25:09 PM',
    })
  })

  it('handles date-only strings and empty/placeholder inputs gracefully', () => {
    expect(splitFormattedDateTime('2026/12/30')).toEqual({ date: '2026/12/30', time: '' })
    expect(splitFormattedDateTime('')).toEqual({ date: '—', time: '' })
    expect(splitFormattedDateTime(null)).toEqual({ date: '—', time: '' })
    expect(splitFormattedDateTime('—')).toEqual({ date: '—', time: '' })
    expect(splitFormattedDateTime('-')).toEqual({ date: '-', time: '' })
  })
})
