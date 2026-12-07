import { describe, expect, it } from 'vitest'

import { formatFailedAttempts } from './common-logs-columns'

describe('formatFailedAttempts', () => {
  it('lists each failed channel with its status and error', () => {
    expect(
      formatFailedAttempts([
        { channel_id: 25, channel_name: 'Claude-kiro', status_code: 529, message: 'upstream overloaded' },
        { channel_id: 26, status_code: 502, error_code: 'bad_response_status_code' },
      ])
    ).toEqual([
      'Claude-kiro · 529 · upstream overloaded',
      '#26 · 502 · bad_response_status_code',
    ])
  })

  it('returns nothing for logs without recorded attempts', () => {
    expect(formatFailedAttempts(undefined)).toEqual([])
  })
})
