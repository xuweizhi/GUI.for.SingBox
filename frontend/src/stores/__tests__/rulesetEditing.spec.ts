import { mount, flushPromises } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { beforeEach, expect, it, vi } from 'vitest'
import { parse } from 'yaml'

const mocks = vi.hoisted(() => ({
  files: new Map<string, string>(),
  failPath: '',
  emit: vi.fn(),
  http: vi.fn(),
  error: vi.fn(),
}))
vi.mock('@/lang', () => ({ default: { global: { t: (key: string) => key } } }))
vi.mock('@/bridge', () => ({
  AbsolutePath: vi.fn(async (name: string) =>
    name.startsWith('/') ? name : '/app/' + name.replace(/^\.\//, ''),
  ),
  FileSHA256: vi.fn(async () => 'a'.repeat(64)),
  FileExists: vi.fn(async (path: string) => mocks.files.has(path)),
  ReadFile: vi.fn(async (path: string) => {
    if (!mocks.files.has(path)) throw new Error('missing')
    return mocks.files.get(path)!
  }),
  WriteFile: vi.fn(
    async (
      path: string,
      content: string,
      opts?: { Related?: { path: string; content: string }[] },
    ) => {
      if (mocks.failPath === path || opts?.Related?.some((file) => file.path === mocks.failPath)) {
        mocks.failPath = ''
        throw new Error('disk full')
      }
      mocks.files.set(path, content)
      for (const file of opts?.Related ?? []) mocks.files.set(file.path, file.content)
    },
  ),
  RemoveFile: vi.fn(async (path: string) => mocks.files.delete(path)),
  CopyFile: vi.fn(),
  Download: vi.fn(),
  HttpGet: mocks.http,
}))
vi.mock('vue-i18n', () => ({ useI18n: () => ({ t: (key: string) => key }) }))
vi.mock('@/utils', async () => ({
  deepClone: (value: unknown) => JSON.parse(JSON.stringify(value)),
  ignoredError: async (fn: (...args: any[]) => any, ...args: any[]) => {
    try {
      return await fn(...args)
    } catch {
      return undefined
    }
  },
  message: { error: mocks.error },
  asyncPool: vi.fn(),
  stringifyNoFolding: JSON.stringify,
  eventBus: { emit: mocks.emit },
  isValidRulesJson: vi.fn(),
  migrateRulesets: vi.fn(),
  omitArray: (items: any[], keys: string[]) =>
    items.map((item) =>
      Object.fromEntries(Object.entries(item).filter(([key]) => !keys.includes(key))),
    ),
}))
vi.mock('@/stores/profiles', () => ({ useProfilesStore: vi.fn() }))
vi.mock('@/stores', async () => ({
  useRulesetsStore: (await import('@/stores/rulesets')).useRulesetsStore,
}))
import { WriteFile, Download, RemoveFile, CopyFile } from '@/bridge'
import { RulesetsFilePath } from '@/constant/app'
import { useResourceVersions } from '@/stores/resourceVersions'
import { useRulesetsStore } from '@/stores/rulesets'
import RulesetView from '@/views/RulesetsView/components/RulesetView.vue'

const path = 'data/rulesets/test.json'
const original = JSON.stringify({ version: 4, rules: [{ domain: ['old.example'] }] })
const edited = JSON.stringify({
  version: 4,
  rules: [{ domain: ['new.example', 'second.example'] }],
})
const makeRule = (type: 'Http' | 'File' = 'Http'): App.RuleSet => ({
  id: 'rules',
  name: 'Rules',
  type,
  format: 'source',
  path,
  url: 'https://example.invalid/rules.json',
  disabled: false,
  count: 1,
  updateTime: 0,
})

beforeEach(() => {
  setActivePinia(createPinia())
  vi.clearAllMocks()
  mocks.failPath = ''
  mocks.files.clear()
  mocks.files.set(path, original)
  mocks.files.set(RulesetsFilePath, JSON.stringify([makeRule()]))
})

it.each(['./' + path, '/app/' + path])(
  'validates the local SRS in place for %s',
  async (source) => {
    const store = useRulesetsStore()
    const input = { ...makeRule('File'), format: 'binary' as const, url: source }
    store.rulesets.push(input)
    useResourceVersions().track(RulesetsFilePath, JSON.stringify([input]))
    vi.mocked(WriteFile).mockResolvedValueOnce(undefined!)
    await store.updateRuleset('rules')
    expect(CopyFile).not.toHaveBeenCalled()
    expect(WriteFile).toHaveBeenCalledWith(
      path,
      '',
      expect.objectContaining({
        SourceDigest: 'a'.repeat(64),
        ExpectedSHA256: 'a'.repeat(64),
        SourceStage: undefined,
      }),
    )
    expect(store.rulesets[0]?.updateTime).toBeGreaterThan(0)
  },
)

it.each(['Http', 'File'] as const)(
  'saves %s source edits without downloading over them',
  async (type) => {
    const store = useRulesetsStore()
    store.rulesets.push(makeRule(type))
    const submit = vi.fn()
    const wrapper = mount(RulesetView, {
      props: { id: 'rules' },
      global: {
        provide: { cancel: vi.fn(), submit },
        stubs: {
          CodeEditor: {
            props: ['modelValue'],
            emits: ['update:modelValue'],
            template:
              '<textarea :value="modelValue" @input="$emit(\'update:modelValue\', $event.target.value)" />',
          },
        },
      },
    })
    await flushPromises()
    await wrapper.get('textarea').setValue(edited)
    await (wrapper.vm as any).modalSlots.submit().props.onClick()
    expect(mocks.error).not.toHaveBeenCalled()
    expect(mocks.files.get(path)).toBe(edited)
    expect(store.rulesets[0]?.count).toBe(2)
    expect(parse(mocks.files.get(RulesetsFilePath)!)[0].count).toBe(2)
    expect(mocks.http).not.toHaveBeenCalled()
    expect(submit).toHaveBeenCalledOnce()
    expect(mocks.emit).toHaveBeenCalledWith('rulesetChange', { id: 'rules' })
    wrapper.unmount()
  },
)

it('rolls source and metadata back when persisting metadata fails', async () => {
  const store = useRulesetsStore()
  store.rulesets.push(makeRule())
  mocks.failPath = RulesetsFilePath
  await expect(store.saveLocalRuleset('rules', edited)).rejects.toThrow('disk full')
  expect(mocks.files.get(path)).toBe(original)
  expect(parse(mocks.files.get(RulesetsFilePath)!)[0].count).toBe(1)
  expect(store.rulesets[0]?.count).toBe(1)
  expect(store.rulesets[0]?.updateTime).toBe(0)
  expect(mocks.emit).not.toHaveBeenCalled()
})

it.each(['{}', '{"rules":{}}', '{"version":4,"rules":[null]}', 'broken'])(
  'rejects malformed ruleset content %s before writing',
  async (content) => {
    const store = useRulesetsStore()
    store.rulesets.push(makeRule())
    await expect(store.saveLocalRuleset('rules', content)).rejects.toThrow(
      'Not a valid ruleset data',
    )
    expect(mocks.files.get(path)).toBe(original)
    expect(mocks.emit).not.toHaveBeenCalled()
  },
)

it('serializes additions at the configured path without downgrading the ruleset', async () => {
  const store = useRulesetsStore()
  store.rulesets.push({ ...makeRule(), id: 'direct' })
  await Promise.all([
    store.appendRules('direct', [{ domain: 'first.example' }]),
    store.appendRules('direct', [{ domain: 'second.example' }]),
  ])
  expect(JSON.parse(mocks.files.get(path)!)).toEqual({
    version: 4,
    rules: [{ domain: ['old.example', 'first.example', 'second.example'] }],
  })
  expect(store.rulesets[0]?.count).toBe(3)
  expect(mocks.files.has('data/rulesets/direct.json')).toBe(false)
})

it.each(['Http', 'File'] as const)(
  'publishes a %s binary update only after verification',
  async (type) => {
    const store = useRulesetsStore()
    const input = {
      ...makeRule(type),
      format: 'binary' as const,
      url: type === 'Http' ? 'https://example.test/srs' : path,
      updateTime: 9,
    }
    store.rulesets.push(input)
    useResourceVersions().track(RulesetsFilePath, JSON.stringify([input]))
    vi.mocked(WriteFile).mockRejectedValueOnce(new Error('SRS_INVALID: damaged'))
    await expect(store.updateRuleset('rules')).rejects.toThrow('rulesets.SRS_INVALID')
    expect(store.rulesets[0]).toMatchObject({ updateTime: 9, updating: false })
    expect(mocks.emit).not.toHaveBeenCalled()
    const expected = expect.objectContaining({
      SourceDigest: 'a'.repeat(64),
      ExpectedSHA256: 'a'.repeat(64),
      SourceStage: type === 'File' ? undefined : expect.stringMatching(/^[0-9a-f]{64}$/),
    })
    expect(WriteFile).toHaveBeenCalledWith(path, '', expected)
    expect(mocks.files.get(path)).toBe(original)
    if (type === 'Http') {
      expect(Download).toHaveBeenCalledOnce()
      expect(RemoveFile).toHaveBeenCalledWith(vi.mocked(Download).mock.calls[0]![1])
    } else {
      expect(Download).not.toHaveBeenCalled()
      expect(RemoveFile).not.toHaveBeenCalled()
    }
    vi.mocked(WriteFile).mockResolvedValueOnce(undefined!)
    await store.updateRuleset('rules')
    expect(store.rulesets[0]?.updateTime).toBeGreaterThan(9)
    expect(mocks.emit).toHaveBeenCalledExactlyOnceWith('rulesetChange', { id: 'rules' })
  },
)
