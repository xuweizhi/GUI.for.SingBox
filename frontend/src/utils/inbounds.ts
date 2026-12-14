import { Inbound } from '@/enums/kernel'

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
