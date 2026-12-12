import { describe, it, expect } from 'vitest'

import { readAnnouncement, day, subscriptionAlerts } from '../subscriptionAlerts'
const now = day * 10
const base = {
  type: 'Http',
  total: 100,
  download: 90,
  upload: 0,
  expire: now + 7 * day,
  usageUpdatedAt: now,
  usageSnapshotFields: ['total', 'download', 'upload', 'expire'],
} as App.Subscription
describe('subscription alerts', () => {
  it('uses strict quota thresholds, positive expiry and fresh complete fields', () => {
    const alerts = (values: Partial<App.Subscription>) =>
      subscriptionAlerts({ ...base, ...values }, now).warnings
    expect(alerts({})).toEqual(['expires'])
    expect(alerts({ upload: 1, expire: now })).toEqual(['expired', 'low'])
    expect(alerts({ upload: 10, expire: 0 })).toEqual(['depleted'])
    expect(alerts({ upload: 11, expire: now + 7 * day + 1 })).toEqual(['depleted'])
    expect(alerts({ upload: 10, usageSnapshotFields: ['upload', 'total'] })).toEqual([])
    expect(alerts({ upload: 10, usageUpdatedAt: now - day })).toEqual([])
    expect(alerts({ disabled: true })).toEqual([])
    expect(alerts({ total: 0, expire: 0 })).toEqual([])
  })
  it('accepts plain and encoded announcements and strips controls without executing markup', () => {
    expect(readAnnouncement({ annouNce: ['base64:5YWs5ZGK'] })).toBe('公告')
    expect(readAnnouncement({ 'profile-announcement': ' \u202e<b>hello</b> ' })).toBe(
      '<b>hello</b>',
    )
    expect(readAnnouncement({ announce: 'base64:AA!' })).toBeUndefined()
    expect(readAnnouncement({ announce: 'x'.repeat(2000) })).toHaveLength(1024)
    expect(readAnnouncement({ announce: '' })).toBe('')
    expect(readAnnouncement({})).toBeUndefined()
  })
})
