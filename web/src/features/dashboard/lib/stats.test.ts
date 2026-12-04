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
  it('covers today from local midnight and ends an hour ahead', () => {
    const now = new Date(2026, 11, 4, 17, 45, 30).getTime()
    expect(getDashboardRange(1, now)).toEqual({
      startMs: new Date(2026, 11, 4, 0, 0, 0).getTime(),
      endMs: now + 3600 * 1000,
    })
  })

  it('counts today as the last of the requested days', () => {
    const now = new Date(2026, 11, 4, 9, 0, 0).getTime()
    expect(getDashboardRange(7, now).startMs).toBe(
      new Date(2026, 10, 28, 0, 0, 0).getTime()
    )
  })
})
