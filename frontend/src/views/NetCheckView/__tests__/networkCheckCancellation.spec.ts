import { describe, expect, it } from 'vitest'

import { parseNetworkCheckTarget } from '@/views/NetCheckView/networkCheckTarget'
import { useNetworkCheck, type NetworkCheckDeps } from '@/views/NetCheckView/useNetworkCheck'

const offline: NetworkCheckDeps = {
  probeApiAvailability: async () => undefined,
  getKernelProxyEndpoint: async () => ({
    schema: 'http',
    host: '127.0.0.1',
    port: 1234,
    username: '',
    password: '',
  }),
  httpHead: async () => ({ status: 204 }),
  httpGet: async () => ({ status: 204 }),
  tcpPing: async () => 1,
}
describe('diagnostic state (no network)', () => {
  it('rejects explicitly unsupported URL schemes without changing the destination host', () => {
    expect(() => parseNetworkCheckTarget('ftp://files.invalid/pub')).toThrow(
      'netCheck.invalidTarget',
    )
  })
  it('stops showing tasks as running once cancellation completes', async () => {
    const pending = Promise.withResolvers<undefined>()
    const state = useNetworkCheck({ ...offline, probeApiAvailability: () => pending.promise })
    const run = state.run('https://first.invalid')
    expect(state.running.value).toBe(true)
    state.cancel()
    pending.resolve(undefined)
    await run
    expect(state.running.value).toBe(false)
    expect(state.groups.value.filter((g) => g.status === 'running').map((g) => g.id)).toEqual([])
  })
  it('does not present previous results as results for an invalid new destination', async () => {
    const state = useNetworkCheck(offline)
    await state.run('https://first.invalid')
    expect(state.groups.value[0]?.status).toBe('success')
    state.input.value = 'http://'
    await expect(state.run()).rejects.toThrow('netCheck.invalidTarget')
    expect(state.groups.value.map((g) => g.id)).toEqual([])
  })
})
