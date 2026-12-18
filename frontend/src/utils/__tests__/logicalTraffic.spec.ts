import { spawn, spawnSync } from 'node:child_process'
import { createSocket, type Socket as Datagram } from 'node:dgram'
import { once } from 'node:events'
import { mkdtempSync, writeFileSync, rmSync } from 'node:fs'
import { createServer, createConnection, type Server } from 'node:net'
import { tmpdir } from 'node:os'
import { delimiter, join } from 'node:path'
import { createPinia, setActivePinia } from 'pinia'
import { it, expect, vi, beforeEach } from 'vitest'

import { DefaultRouteRule, DefaultDnsRule } from '@/constant/profile'
import { RuleType } from '@/enums/kernel'
import { generateConfig } from '@/utils/generator'
import {
  logicalPreview,
  serializeLogical,
  type LogicalDraft,
  type LogicalContext,
} from '@/utils/logicalRules'
import { restoreProfile } from '@/utils/restorer'

vi.mock('@/bridge', () => ({ ReadFile: vi.fn(), WriteFile: vi.fn(), EventsOn: () => () => {} }))
vi.mock('@/lang', () => ({
  default: { global: { t: (k: string) => k, locale: { value: 'en' }, availableLocales: ['en'] } },
  loadLocale: vi.fn(),
}))
beforeEach(() => {
  setActivePinia(createPinia())
})

const host = '127.0.0.1'
const binaries = (process.env.SING_BOX_TEST_BINARIES || '').split(delimiter).filter(Boolean)
const listen = async (server: Server) => {
  server.listen(0, host)
  await once(server, 'listening')
  return (server.address() as { port: number }).port
}
const bind = async (socket: Datagram) => {
  socket.bind(0, host)
  await once(socket, 'listening')
  return socket.address().port
}
const freePort = async (dns: boolean) => {
  if (dns) {
    const socket = createSocket('udp4')
    const port = await bind(socket)
    socket.close()
    return port
  }
  const server = createServer()
  const port = await listen(server)
  server.close()
  return port
}

async function documentFor(
  section: 'route' | 'dns',
  mode: 'and' | 'or',
  ports: number[],
  upstreams: number[],
) {
  const dns = section === 'dns'
  const profile = restoreProfile(
    {
      inbounds: ['work', 'other'].map((tag, i) => ({
        type: dns ? 'direct' : 'http',
        tag,
        listen: host,
        listen_port: ports[i],
        ...(dns ? { network: 'udp', override_address: host, override_port: 53 } : {}),
      })),
      outbounds: dns
        ? [{ type: 'direct', tag: 'local' }]
        : ['video', 'fallback'].map((tag, i) => ({
            type: 'http',
            tag,
            server: host,
            server_port: upstreams[i],
          })),
      route: {
        rules: dns
          ? [{ inbound: ['work', 'other'], action: 'hijack-dns' }, { action: 'reject' }]
          : [],
        final: dns ? 'local' : 'fallback',
        default_domain_resolver: dns ? 'other-dns' : 'system',
        rule_set: [{ type: 'inline', tag: 'media', rules: [{ domain_suffix: ['example.test'] }] }],
      },
      dns: {
        disable_cache: true,
        servers: dns
          ? ['media-dns', 'other-dns'].map((tag, i) => ({
              type: 'udp',
              tag,
              server: host,
              server_port: upstreams[i],
            }))
          : [{ type: 'local', tag: 'system' }],
        rules: [],
        final: dns ? 'other-dns' : 'system',
      },
    },
    'Loopback',
  )
  const ctx: LogicalContext = {
    section,
    inbounds: profile.inbounds.map((i) => ({ value: i.id, label: i.tag })),
    ruleSets: profile.route.rule_set,
  }
  const draft: LogicalDraft = {
    mode,
    rules: [{ field: 'inbound', array: true, values: [profile.inbounds[0]!.id] }],
  }
  if (!dns) draft.rules.push({ field: 'port', array: true, values: ['443'] })
  if (mode === 'and') {
    if (!dns) draft.rules.push({ field: 'network', array: false, values: ['tcp'] })
    draft.rules.push(
      { field: 'rule_set', array: true, values: [profile.route.rule_set[0]!.id] },
      { field: 'domain_suffix', array: true, values: ['internal.example.test'], invert: true },
    )
  } else if (dns) draft.rules.push({ field: 'domain', array: true, values: ['play.example.test'] })
  const payload = JSON.stringify(serializeLogical(draft, ctx), null, 2)
  const servers = profile.dns.servers.map((s) => ({ label: s.tag, value: s.id }))
  const outbounds = [{ label: 'video', value: 'video' }]
  const match = { payload, type: RuleType.Inline }
  const routeRule = { ...DefaultRouteRule(), ...match, outbound: 'video' }
  const dnsRule = {
    ...DefaultDnsRule(),
    ...match,
    server: servers.find((s) => s.label === 'media-dns')?.value || '',
  }
  if (dns) profile.dns.rules.push(dnsRule)
  else profile.route.rules.push(routeRule)
  const options = {
    enablePluginProcessing: false,
    enableScriptProcessing: false,
    enableStableConfigCompat: false,
    enableMixinProcessing: false,
  }
  const config = JSON.parse(JSON.stringify(await generateConfig(profile, options)))
  expect(config[section].rules[0]).toEqual(
    JSON.parse(logicalPreview(payload, dns ? dnsRule : routeRule, outbounds, servers)),
  )
  const again = restoreProfile(config, 'Round trip')
  const next = await generateConfig(again, options)
  expect(JSON.parse(JSON.stringify(next[section].rules[0]))).toEqual(config[section].rules[0])
  config.experimental = {}
  config.route.auto_detect_interface = false
  config.log = { level: 'info' }
  return config
}

async function httpProbe(port: number, name: string, dest: number) {
  const client = createConnection(port, host)
  client.setTimeout(2000, () => client.destroy(new Error('HTTP timeout')))
  try {
    await once(client, 'connect')
    client.write(`CONNECT ${name}:${dest} HTTP/1.1\r\nHost: ${name}:${dest}\r\n\r\n`)
    // A 200 from the inbound alone does not prove which outbound connected.
    // Read a complete response from inside the tunnel, including its EOF.
    let reply = ''
    let sent = false
    for await (const chunk of client) {
      reply += String(chunk)
      if (!sent && reply.includes('\r\n\r\n')) {
        expect(reply.split('\r\n')[0]).toContain(' 200 ')
        sent = true
        client.write('probe\n')
      }
    }
    return reply.split('\r\n\r\n')[1]
  } finally {
    client.destroy()
  }
}
async function dnsProbe(port: number, name: string) {
  const client = createSocket('udp4')
  const timer = setTimeout(() => client.emit('error', new Error('DNS timeout')), 2000)
  try {
    const question = Buffer.concat([
      Buffer.from('02a501000001000000000000', 'hex'),
      ...name
        .split('.')
        .map((part) => Buffer.concat([Buffer.from([part.length]), Buffer.from(part)])),
      Buffer.from('0000010001', 'hex'),
    ])
    client.send(question, port, host)
    const [reply] = await once(client, 'message')
    expect(reply.subarray(0, 2)).toEqual(question.subarray(0, 2))
    expect(reply.readUInt16BE(6)).toBe(1)
    return reply.subarray(-4).join('.')
  } finally {
    clearTimeout(timer)
    client.close()
  }
}

for (const section of ['route', 'dns'] as const)
  for (const mode of ['and', 'or'] as const) {
    it(
      'round trips and routes generated ' + section + ' ' + mode + ' conditions',
      async () => {
        const dns = section === 'dns'
        const cleanup: (() => void)[] = []
        const dir = mkdtempSync(join(tmpdir(), 'gsb-logical-'))
        const upstreamErrors: Error[] = []
        try {
          const ports = [await freePort(dns), await freePort(dns)]
          const upstreams: number[] = []
          for (const index of [1, 2]) {
            if (dns) {
              const server = createSocket('udp4')
              server.on('message', (msg, peer) => {
                const answer = Buffer.concat([
                  msg.subarray(0, 2),
                  Buffer.from('81800001000100000000', 'hex'),
                  msg.subarray(12, msg.indexOf(0, 12) + 5),
                  Buffer.from('c00c00010001000000000004c00002', 'hex'),
                  Buffer.from([index]),
                ])
                server.send(answer, peer.port, host)
              })
              upstreams.push(await bind(server))
              cleanup.push(() => server.close())
            } else {
              const server = createServer((socket) => {
                let request = ''
                let connected = false
                socket.on('error', (err) => upstreamErrors.push(err))
                socket.on('data', (data) => {
                  request += String(data)
                  if (!connected && request.includes('\r\n\r\n')) {
                    if (!request.startsWith('CONNECT ')) return socket.destroy()
                    connected = true
                    socket.write('HTTP/1.1 200 Connection established\r\n\r\n')
                  }
                  if (connected && request.endsWith('\r\n\r\nprobe\n')) {
                    socket.end(`upstream-${index}\n`)
                  }
                })
              })
              upstreams.push(await listen(server))
              cleanup.push(() => server.close())
            }
          }
          const config = await documentFor(section, mode, ports, upstreams)
          writeFileSync(join(dir, 'test.json'), JSON.stringify(config))
          for (const bin of binaries) {
            const args = ['--disable-color', '-c', 'test.json', '-D', dir]
            const check = spawnSync(bin, ['check', ...args], {
              cwd: dir,
              timeout: 5000,
              encoding: 'utf8',
            })
            expect(check.status, check.stderr).toBe(0)
            const core = spawn(bin, ['run', ...args], { cwd: dir })
            try {
              await new Promise<void>((resolve, reject) => {
                let output = ''
                const timer = setTimeout(() => reject(new Error(output)), 5000)
                const receive = (buf: Buffer) => {
                  output += buf.toString()
                  if (output.includes('sing-box started')) {
                    clearTimeout(timer)
                    resolve()
                  }
                }
                core.stdout.on('data', receive)
                core.stderr.on('data', receive)
                core.once('exit', () => {
                  clearTimeout(timer)
                  reject(new Error(output))
                })
                core.once('error', reject)
              })
              for (const [i, port] of ports.entries()) {
                for (const name of [
                  'play.example.test',
                  'internal.example.test',
                  'other.invalid',
                ]) {
                  if (dns) {
                    const hit =
                      mode === 'and'
                        ? i === 0 && name === 'play.example.test'
                        : i === 0 || name === 'play.example.test'
                    expect(await dnsProbe(port, name)).toBe(hit ? '192.0.2.1' : '192.0.2.2')
                  } else
                    for (const dest of [443, 8443]) {
                      const hit =
                        mode === 'and'
                          ? i === 0 && name === 'play.example.test' && dest === 443
                          : i === 0 || dest === 443
                      expect(await httpProbe(port, name, dest)).toBe(
                        hit ? 'upstream-1\n' : 'upstream-2\n',
                      )
                    }
                }
              }
            } finally {
              if (core.exitCode === null && core.signalCode === null) {
                const exited = once(core, 'exit')
                core.kill('SIGTERM')
                const timer = setTimeout(() => core.kill('SIGKILL'), 2000)
                await exited
                clearTimeout(timer)
              }
            }
          }
          expect(upstreamErrors).toEqual([])
        } finally {
          for (const close of cleanup) close()
          rmSync(dir, { recursive: true, force: true })
        }
      },
      30000,
    )
  }

it.each([true, false])(
  'uses the same outer action and inversion in JSON preview and generation (invert %s)',
  async (invert) => {
    const profile = restoreProfile(
      {
        inbounds: [],
        outbounds: [{ type: 'direct', tag: 'local' }],
        route: { rules: [], final: 'local' },
        dns: { servers: [{ type: 'local', tag: 'system' }], rules: [], final: 'system' },
      },
      'Outer fields',
    )
    const match = {
      type: 'logical',
      mode: 'and',
      rules: [{ domain_suffix: ['example.test'], invert: true }],
      action: 'reject',
      invert: !invert,
    }
    const payload = JSON.stringify(match)
    const common = { type: RuleType.Inline, payload, invert }
    const routeRule = { ...DefaultRouteRule(), ...common, outbound: 'local' }
    const dnsRule = { ...DefaultDnsRule(), ...common, server: profile.dns.servers[0]!.id }
    profile.dns.rules.push(dnsRule)
    profile.route.rules.push(routeRule)
    const doc = JSON.parse(
      JSON.stringify(
        await generateConfig(profile, {
          enablePluginProcessing: false,
          enableScriptProcessing: false,
          enableStableConfigCompat: false,
          enableMixinProcessing: false,
        }),
      ),
    )
    for (const [section, rule] of [
      ['route', routeRule],
      ['dns', dnsRule],
    ] as const) {
      const preview = JSON.parse(
        logicalPreview(
          payload,
          rule,
          [{ value: routeRule.outbound, label: 'local' }],
          [{ value: dnsRule.server, label: 'system' }],
        ),
      )
      expect(preview.action).toBe('route')
      expect(preview.invert ?? false).toBe(invert)
      expect(preview.rules).toEqual(match.rules)
      expect(doc[section].rules[0]).toEqual(preview)
      expect(rule.payload).toEqual(payload)
    }
  },
)
