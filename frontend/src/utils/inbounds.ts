import { Inbound } from '@/enums/kernel'

export const tunSetFields = ['route_address_set', 'route_exclude_address_set'] as const
export type TunSetField = (typeof tunSetFields)[number]

// Imported fields live in native. Some existing profiles store them directly
// on tun, which takes precedence when the final inbound is assembled.
export function tunSetOwner(inbound: App.Inbound, field: TunSetField): Recordable | undefined {
  if (inbound.type !== Inbound.Tun) return
  if (inbound.tun && Object.hasOwn(inbound.tun, field)) return inbound.tun
  return inbound.native
}

export const knownTunDNSMode = (value: unknown): value is App.TunDNSMode =>
  value === 'native' || value === 'disabled' || value === 'hijack'

export const tunDNSMode = (inbound: App.Inbound): unknown =>
  inbound.type === Inbound.Tun ? (inbound.tun?.dns_mode ?? inbound.native?.dns_mode) : undefined

export function setTunDNSMode(inbound: App.Inbound, mode: unknown) {
  if (inbound.type !== Inbound.Tun || !inbound.tun || (mode !== '' && !knownTunDNSMode(mode)))
    return
  const current = tunDNSMode(inbound)
  if (current !== undefined && !knownTunDNSMode(current)) return
  if (mode === '') delete inbound.tun.dns_mode
  else inbound.tun.dns_mode = mode
  if (inbound.native) {
    delete inbound.native.dns_mode
    if (!Object.keys(inbound.native).length) delete inbound.native
  }
}

export const generateInbounds = (inbounds: App.Inbound[]) => {
  return inbounds.flatMap((inbound) => {
    if (!inbound.enable) return []
    if (inbound.type !== Inbound.Tun && inbound.type !== Inbound.Direct) {
      const users = inbound[inbound.type]!.users.map((user) => {
        const separator = user.indexOf(':')
        return {
          username: separator === -1 ? user : user.slice(0, separator),
          password: separator === -1 ? '' : user.slice(separator + 1),
        }
      })
      return {
        ...inbound.native,
        type: inbound.type,
        tag: inbound.tag,
        ...inbound[inbound.type]!.listen,
        users: users.length > 0 ? users : undefined,
      }
    }
    if (inbound.type === Inbound.Direct) {
      return {
        ...inbound.native,
        type: inbound.type,
        tag: inbound.tag,
        ...inbound.direct!.listen,
        ...(inbound.direct!.network ? { network: inbound.direct!.network } : {}),
      }
    }
    if (inbound.type === Inbound.Tun) {
      return {
        ...inbound.native,
        type: inbound.type,
        tag: inbound.tag,
        ...inbound.tun!,
        route_address: inbound.tun!.route_address?.length ? inbound.tun!.route_address : undefined,
        route_exclude_address: inbound.tun!.route_exclude_address?.length
          ? inbound.tun!.route_exclude_address
          : undefined,
      }
    }
  })
}
