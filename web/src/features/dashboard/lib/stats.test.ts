import { describe, expect, it } from 'vitest'

import { getDashboardRange } from './filters'
import { elapsedMinutes } from './stats'

describe('elapsedMinutes', () => {
  it('stops at now when the range ends in the future', () => {
    // Range 00:00 -> 18:45, now 17:45: 1,065 minutes have data, not 1,125.
    expect(elapsedMinutes(0, 1125 * 60, 1065 * 60)).toBe(1065)
  })

  it('uses the range end when it is in the past', () => {
    expect(elapsedMinutes(0, 1440 * 60, 5000 * 60)).toBe(1440)
  })

  it('never goes negative', () => {
    expect(elapsedMinutes(600, 1200, 300)).toBe(0)
  })
})

describe('getDashboardRange', () => {
  it('starts on a whole hour and ends an hour ahead', () => {
    const now = Date.UTC(2026, 11, 4, 10, 45, 30)
    expect(getDashboardRange(1, now)).toEqual({
      startMs: Date.UTC(2026, 11, 3, 10, 0, 0),
      endMs: Date.UTC(2026, 11, 4, 11, 45, 30),
    })
  })

  it('spans the requested number of days', () => {
    const now = Date.UTC(2026, 11, 4, 10, 0, 0)
    expect(getDashboardRange(7, now).startMs).toBe(Date.UTC(2026, 10, 27, 10, 0, 0))
  })
})
