import { Request } from '@/api/request'
import { WebSockets } from '@/api/websocket'
import { useProfilesStore, useWebuiAuthStore } from '@/stores'
import { formatProxyHost, normalizeProxyHost } from '@/utils'

import type {
  CoreApiConfig,
  CoreApiDnsQueryResponse,
  CoreApiProxies,
  CoreApiConnections,
  CoreApiWsDataMap,
} from '@/types/kernel'

import { runtimeController } from './runtimeController'

type WsKey = keyof CoreApiWsDataMap
type WsChannel<K extends WsKey> = {
  url: string
  params?: Recordable
  handlers: Array<(data: CoreApiWsDataMap[K]) => void>
  isActive: boolean
  connect?: () => void
  disconnect?: () => void
}

export enum Api {
  Configs = '/configs',
  Memory = '/memory',
  Proxies = '/proxies',
  ProxyDelay = '/proxies/{0}/delay',
  Connections = '/connections',
  DnsQuery = '/dns/query',
  Traffic = '/traffic',
  Logs = '/logs',
}

const resolveController = (controller: string, defaultPort: number) => {
  const trimmed = controller.trim()
  if (!trimmed) {
    return {
      host: '127.0.0.1',
      port: defaultPort,
    }
  }

  if (trimmed.startsWith('[')) {
    const match = trimmed.match(/^\[([^\]]+)\](?::(\d+))?$/)
    return {
      host: normalizeProxyHost(match?.[1] || ''),
      port: Number(match?.[2] || defaultPort),
    }
  }

  const separatorIndex = trimmed.lastIndexOf(':')
  if (separatorIndex === -1) {
    return {
      host: normalizeProxyHost(trimmed),
      port: defaultPort,
    }
  }

  return {
    host: normalizeProxyHost(trimmed.slice(0, separatorIndex).trim()),
    port: Number(trimmed.slice(separatorIndex + 1)) || defaultPort,
  }
}

const setupCoreApi = (protocol: 'http' | 'ws') => {
  const api = runtimeController() ?? useProfilesStore().currentProfile?.experimental.clash_api
  const controller = api?.external_controller || '127.0.0.1:20123'
  const { host, port } = resolveController(controller, 20123)

  const wsProtocol = window.location.protocol === 'https:' ? 'wss' : 'ws'
  const controllerPath = encodeURIComponent(`${formatProxyHost(host)}:${port}`)
  const base =
    protocol === 'http'
      ? `${window.location.origin}/__webui/core/${controllerPath}`
      : `${wsProtocol}://${window.location.host}/__webui/core/ws/${controllerPath}`
  const bearer = api?.secret || ''

  if (protocol === 'http') {
    request.base = base
    request.bearer = bearer
  } else {
    websocket.base = base
    websocket.bearer = bearer
  }
}

const request = new Request({
  beforeRequest: () => setupCoreApi('http'),
  timeout: 60 * 1000,
  sessionRevision: () => useWebuiAuthStore().sessionRevision,
  onUnauthorized: (revision) => useWebuiAuthStore().handleUnauthorized(revision),
})
const websocket = new WebSockets({ beforeConnect: () => setupCoreApi('ws') })

const wsChannels: {
  [K in WsKey]: WsChannel<K>
} = {
  logs: { url: Api.Logs, isActive: false, handlers: [], params: { level: 'trace' } },
  memory: { url: Api.Memory, isActive: false, handlers: [] },
  traffic: { url: Api.Traffic, isActive: false, handlers: [] },
  connections: { url: Api.Connections, isActive: false, handlers: [] },
}

const createCoreWSHandlerRegister = <K extends WsKey>(key: K) => {
  const channel = wsChannels[key]

  return (cb: (data: CoreApiWsDataMap[K]) => void) => {
    channel.handlers.push(cb)

    if (!channel.isActive && channel.connect) {
      channel.connect()
      channel.isActive = true
    }

    const unregister = () => {
      const idx = channel.handlers.indexOf(cb)
      idx !== -1 && channel.handlers.splice(idx, 1)
      if (channel.isActive && channel.disconnect && channel.handlers.length === 0) {
        channel.disconnect()
        channel.isActive = false
      }
    }
    return unregister
  }
}

// restful api
export const probeApiAvailability = () => request.get<{ version?: string }>('/version')
export const getConfigs = () => request.get<CoreApiConfig>(Api.Configs)
export const setConfigs = (body = {}) => request.patch<null>(Api.Configs, body)
export const getProxies = () => request.get<CoreApiProxies>(Api.Proxies)
export const getConnections = () => request.get<CoreApiConnections>(Api.Connections)
export const dnsQuery = (name: string) => {
  return request.get<CoreApiDnsQueryResponse>(Api.DnsQuery, { name })
}
// Karing's optional Clash API extension (with_karing). Stock cores return HTTP 404.
export const queryCoreRoute = (domain: string, ip: string) =>
  request.getOptional<{ err?: string; rule?: string; chain?: string[]; outbound?: string }>(
    '/karing/outboundQuery',
    { domain, ip },
  )
export const queryDNSViaNode = (
  server: Recordable,
  domain: string,
  queryType: string,
  proxy: string,
) => {
  // with_karing creates a temporary resolver backed by the active outbound manager,
  // so it can also probe stateful endpoints that cannot be duplicated in another process.
  const transport: Recordable = { ...server, detour: proxy }
  delete transport.domain_resolver
  return request.postOptional<{ err?: string; latency?: number; addr?: string[] }>(
    '/karing/dnsQuery',
    {
      servers: [transport],
      tag: server.tag,
      domain,
      strategy: queryType === 'AAAA' ? 'ipv6_only' : 'ipv4_only',
    },
  )
}
export const getRemoteRulesetCounts = () =>
  request.getOptional<{ result: Record<string, number> | null }>('/karing/remoteRuleSetRulesCount')
export const getRemoteRulesetStates = () =>
  request.getOptional<{
    cached: Record<string, string> | null
    failed: Record<string, string> | null
  }>('/karing/remoteRuleSetStates')
export const deleteConnection = (id: string) => request.delete<null>(Api.Connections + '/' + id)
export const useProxy = (group: string, proxy: string) => {
  return request.put<null>(Api.Proxies + '/' + group, { name: proxy })
}
export const getProxyDelay = (proxy: string, url: string, timeout: number) => {
  return request.get<Record<string, number>>(Api.ProxyDelay.replace('{0}', proxy), {
    url,
    timeout,
  })
}

// websocket api
export const onLogs = createCoreWSHandlerRegister('logs')
export const onMemory = createCoreWSHandlerRegister('memory')
export const onTraffic = createCoreWSHandlerRegister('traffic')
export const onConnections = createCoreWSHandlerRegister('connections')
export const initWebsocket = (onDisconnect?: () => void) => {
  destroyWebsocket()
  Object.values(wsChannels).forEach((channel) => {
    const { connect, disconnect } = websocket.createWS({
      url: channel.url,
      params: channel.params,
      // The logs stream is always subscribed. Check ownership only once per disconnect.
      onDisconnect: channel === wsChannels.logs ? onDisconnect : undefined,
      cb: (data) => channel.handlers.forEach((cb) => cb(data)),
    })
    channel.connect = connect
    channel.disconnect = disconnect
    channel.isActive = false
    if (channel.handlers.length > 0) {
      channel.connect()
      channel.isActive = true
    }
  })
}
export const destroyWebsocket = () => {
  Object.values(wsChannels).forEach((channel) => {
    channel.disconnect?.()
    channel.connect = undefined
    channel.disconnect = undefined
    channel.isActive = false
  })
}
