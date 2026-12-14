import sha256 from 'crypto-js/sha256'
import { createPinia, setActivePinia } from 'pinia'
import { beforeEach, afterEach, expect, it, vi } from 'vitest'
import { nextTick } from 'vue'
import { parse } from 'yaml'

const m = vi.hoisted(() => ({
  disk: new Map<string, string>(),
  failRead: '',
  modeAtReload: '',
  requests: vi.fn(),
  managed: [] as string[],
}))
vi.mock('@/bridge', () => ({
  FileExists: async (p: string) => m.disk.has(p),
  ReadFile: async (p: string) => {
    if (p === m.failRead) throw Error('transient read error')
    if (!m.disk.has(p)) throw Error('missing')
    return m.disk.get(p)!
  },
  WriteFile: async (p: string, data: string, options: { ExpectedSHA256?: string } = {}) => {
    const digest = m.disk.has(p) ? sha256(m.disk.get(p)!).toString() : 'missing'
    if (options.ExpectedSHA256 && options.ExpectedSHA256 !== digest) throw Error('conflict')
    m.disk.set(p, data)
    return ''
  },
  ReadDir: async () => [],
  RemoveFile: vi.fn(async (p: string) => m.disk.delete(p)),
  Requests: m.requests,
  GetSystemProxy: async () => '',
  EventsOn: () => () => {},
  GetScheduledTaskWorkerLogs: async () => [],
  GetScheduledTaskWorkerStatus: async () => ({
    available: true,
    supportedTypes: ['update::all::ruleset'],
    managedTaskIds: [...m.managed],
  }),
  ReloadScheduledTaskWorker: async () => {
    m.modeAtReload = parse(m.disk.get('data/user.yaml')!).requestProxyMode
    m.managed = m.modeAtReload === 'kernel' ? [] : ['r']
  },
}))
vi.mock('vue-i18n', () => ({ useI18n: () => ({ t: (key: string) => key }) }))
vi.mock('@/lang', () => ({
  default: {
    global: { t: (key: string) => key, locale: { value: 'en' }, availableLocales: ['en'] },
  },
  loadLocale: vi.fn(),
}))
vi.mock('@/utils/env', () => ({
  APP_TITLE: 'GUI.for.SingBox',
  APP_VERSION: 'test',
  APP_VERSION_API: '',
  APP_LOCALES_URL: '',
  PROJECT_URL: '',
  TG_GROUP: '',
  TG_CHANNEL: '',
  isDev: false,
}))
vi.mock('@/stores/kernelApi', () => ({
  useKernelApiStore: () => ({ getProxyEndpoint: () => undefined }),
}))
vi.mock('@/stores/env', () => ({ useEnvStore: () => ({ env: {} }) }))

import { UserFilePath, ScheduledTasksFilePath, RulesetsFilePath } from '@/constant/app'
import { RequestProxyMode } from '@/enums/app'
import { RulesetFormat } from '@/enums/kernel'
import { useAppSettingsStore } from '@/stores/appSettings'
import { useRulesetsStore } from '@/stores/rulesets'
import { useScheduledTasksStore } from '@/stores/scheduledtasks'
import { useSubscribesStore } from '@/stores/subscribes'
import { writeFilesWithRollback } from '@/utils/fileTransaction'

const rule = (id: string): App.RuleSet => ({
  id,
  name: id,
  updateTime: 0,
  type: 'Manual',
  format: RulesetFormat.Source,
  url: '',
  path: 'data/rulesets/' + id + '.json',
  count: 0,
  disabled: false,
})
const tick = async () => {
  await nextTick()
  await vi.advanceTimersByTimeAsync(650)
}
beforeEach(() => {
  setActivePinia(createPinia())
  vi.useFakeTimers()
  m.disk.clear()
  m.requests.mockReset()
  m.failRead = ''
  m.modeAtReload = ''
  m.managed = []
  m.disk.set(UserFilePath, 'autoStartKernel: false\nrequestProxyMode: system\n')
  m.disk.set(RulesetsFilePath, JSON.stringify([rule('direct')]))
})
afterEach(() => {
  vi.useRealTimers()
})

it('preserves a different setting saved from another tab', async () => {
  const first = useAppSettingsStore()
  await first.setupAppSettings()
  await tick()
  const second = useAppSettingsStore(createPinia())
  await second.setupAppSettings()
  await tick()
  first.app.autoStartKernel = true
  await tick()
  expect(parse(m.disk.get(UserFilePath)!).autoStartKernel).toBe(true)
  second.app.fontSize = 16
  await tick()
  expect(parse(m.disk.get(UserFilePath)!).autoStartKernel).toBe(true)
})

it('does not erase a rule created from another tab', async () => {
  const first = useRulesetsStore()
  const second = useRulesetsStore(createPinia())
  await first.setupRulesets()
  await second.setupRulesets()
  await first.addRuleset(rule('a'))
  await second.addRuleset(rule('b')).catch(() => undefined)
  expect(parse(m.disk.get(RulesetsFilePath)!).map((r: App.RuleSet) => r.id)).toContain('a')
})

it('preserves the existing rules list on a transient read error', async () => {
  const store = useRulesetsStore()
  m.failRead = RulesetsFilePath
  try {
    await store.setupRulesets()
  } catch {
    return
  }
  m.failRead = ''
  await store.addRuleset(rule('new')).catch(() => undefined)
  expect(parse(m.disk.get(RulesetsFilePath)!).map((r: App.RuleSet) => r.id)).toContain('direct')
})

it('refreshes task ownership after persisting the changed global proxy mode', async () => {
  const settings = useAppSettingsStore()
  await settings.setupAppSettings()
  await tick()
  m.disk.set(
    ScheduledTasksFilePath,
    JSON.stringify([{ id: 'r', type: 'update::all::ruleset', cron: '0 0 1 * *' }]),
  )
  const tasks = useScheduledTasksStore()
  try {
    await tasks.setupScheduledTasks()
    expect(tasks.workerStatus.managedTaskIds).toEqual(['r'])
    settings.app.requestProxyMode = RequestProxyMode.Kernel
    await tick()
    expect(parse(m.disk.get(UserFilePath)!).requestProxyMode).toBe('kernel')
    expect(tasks.workerStatus.managedTaskIds).toEqual([])
  } finally {
    tasks.stopSession()
  }
})

it('does not undo a concurrent successful write on a failed RPC', async () => {
  let data = 'base'
  await expect(
    writeFilesWithRollback([{ path: 'rules.yaml', content: 'local edit' }], {
      exists: async () => true,
      read: async () => data,
      write: async (_path, content) => {
        if (content === 'local edit') {
          data = 'saved in other tab'
          throw Error('write failed')
        }
        data = content
      },
      remove: async () => undefined,
    }),
  ).rejects.toThrow('write failed')
  expect(data).toBe('saved in other tab')
})

it('an explicit kernel-only subscription update cannot silently use the environment', async () => {
  const store = useSubscribesStore()
  const sub = store.getSubscribeTemplate('test', { url: 'https://example.invalid/sub' })
  store.subscribes = [sub]
  m.requests.mockRejectedValue(new Error('mock only'))
  await store.updateSubscribe(sub.id, { requestProxyMode: RequestProxyMode.Kernel }).catch(() => {})
  expect(m.requests.mock.calls.map(([req]) => req.options.Proxy)).not.toContain('')
})

it('adding a quick domain rule keeps existing port constraints independent', async () => {
  const store = useRulesetsStore()
  await store.setupRulesets()
  const path = rule('direct').path
  const original = { network: ['tcp'], port: [80] }
  m.disk.set(path, JSON.stringify({ version: 4, rules: [original] }))
  await store.appendRules('direct', [{ domain: 'new.example' }])
  expect(JSON.parse(m.disk.get(path)!).rules).toEqual([original, { domain: ['new.example'] }])
})
