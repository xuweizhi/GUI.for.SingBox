import { getHeaderValue } from './subscriptionEncryption'

export function readAnnouncement(...sources: Record<string, unknown>[]) {
  for (const key of ['Announce', 'Profile-Announcement', 'Subscription-Announcement']) {
    const value = sources.map((s) => getHeaderValue(s, key)).find((v) => v !== undefined)
    let raw = Array.isArray(value) ? value[0] : value
    if (typeof raw !== 'string') continue
    raw = raw.trim()
    if (raw.length > 8192) return
    if (/^base64:/i.test(raw)) {
      const data = raw.slice(7).trim()
      if (data.length % 4 !== 0) return
      try {
        raw = new TextDecoder('utf-8', { fatal: true }).decode(
          Uint8Array.from(atob(data), (s) => s.charCodeAt(0)),
        )
      } catch {
        return
      }
    }
    const plain = Array.from(String(raw))
      .filter((c) => {
        const n = c.codePointAt(0)!
        return (
          (n >= 32 || n === 9 || n === 10) &&
          !((n >= 127 && n <= 159) || (n >= 0x202a && n <= 0x202e) || (n >= 0x2066 && n <= 0x2069))
        )
      })
      .join('')
      .trim()
    return Array.from(plain).slice(0, 1024).join('')
  }
}

export const day = 86400000
type Warning = 'expired' | 'expires' | 'depleted' | 'low'
export function subscriptionAlerts(sub: App.Subscription, now: number) {
  const warnings: Warning[] = []
  const at = sub.usageUpdatedAt
  // Legacy usageFields is a union of previously observed fields and may mix dates.
  const fields = sub.usageSnapshotFields ?? []
  const stale = !at || at > now || now - at >= day || !fields.length
  const active = sub.type === 'Http' && !sub.disabled
  if (active && !stale) {
    if (fields.includes('expire') && sub.expire > 0 && sub.expire - now <= 7 * day)
      warnings.push(sub.expire <= now ? 'expired' : 'expires')
    if (
      sub.total > 0 &&
      ['total', 'upload', 'download'].every((key) => fields.includes(key)) &&
      sub.upload >= 0 &&
      sub.download >= 0
    ) {
      const remaining = sub.total - sub.upload - sub.download
      if (remaining <= 0) warnings.push('depleted')
      else if (remaining < sub.total / 10) warnings.push('low')
    }
  }
  return { warnings, stale: active && stale && Boolean(at || sub.total || sub.expire) }
}
