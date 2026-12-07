import { describe, expect, it } from 'vitest'

import { buildApiParams, withDefaultTimeRange } from './utils'

type Search = { page?: number; startTime?: number; endTime?: number }

const range = { startMs: 1_000_000, endMs: 5_000_000 }

describe('withDefaultTimeRange', () => {
  it('fills the default range when the URL sets no time range', () => {
    const search: Search = { page: 2 }
    expect(withDefaultTimeRange(search, range)).toEqual({
      page: 2,
      startTime: 1_000_000,
      endTime: 5_000_000,
    })
  })

  it('keeps a range the user put in the URL', () => {
    const search = { startTime: 7_000_000, endTime: 9_000_000 }
    expect(withDefaultTimeRange(search, range)).toBe(search)
    const onlyEnd = { endTime: 9_000_000 }
    expect(withDefaultTimeRange(onlyEnd, range)).toBe(onlyEnd)
  })

  it('leaves the search alone without a default range', () => {
    const search: Search = { page: 1 }
    expect(withDefaultTimeRange(search, undefined)).toBe(search)
  })

  it('queries the default range in seconds instead of the table fallback', () => {
    const params = buildApiParams({
      page: 1,
      pageSize: 10,
      searchParams: withDefaultTimeRange({}, range),
      isAdmin: false,
    })
    expect(params.start_timestamp).toBe(1000)
    expect(params.end_timestamp).toBe(5000)
  })
})
