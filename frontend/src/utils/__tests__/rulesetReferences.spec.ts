import { spawnSync } from 'node:child_process'
import { mkdtempSync, writeFileSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { createPinia, setActivePinia } from 'pinia'
import { beforeEach, expect, it, vi } from 'vitest'

import { generateConfig, restoreProfile, pruneUnusedProfileRulesets } from '@/utils'
import { profileIssues } from '@/utils/profileReferences'

vi.mock('@/bridge', () => ({
  EventsOn: () => () => {},
  ReadFile: vi.fn(),
  WriteFile: vi.fn(),
}))
vi.mock('@/lang', () => ({
  default: {
    global: {
      t: (key: string) => key,
      locale: { value: 'en' },
      availableLocales: ['en'],
    },
  },
  loadLocale: vi.fn(),
}))
beforeEach(() => {
  setActivePinia(createPinia())
})

const gen = async (profile: App.Profile) =>
  JSON.parse(
    JSON.stringify(
      await generateConfig(profile, {
        enablePluginProcessing: false,
        enableScriptProcessing: false,
        enableStableConfigCompat: false,
        enableMixinProcessing: false,
      }),
    ),
  )

const native = (dns: boolean) => ({
  inbounds: [{ type: 'mixed', tag: 'mix', listen: '127.0.0.1', listen_port: 13001 }],
  outbounds: [{ type: 'direct', tag: 'local' }],
  dns: {
    servers: [{ type: 'local', tag: 'system' }],
    final: 'system',
    rules: dns
      ? [
          {
            type: 'logical',
            mode: 'and',
            rules: [{ inbound: ['mix'] }, { rule_set: ['test-set'], invert: true }],
            action: 'route',
            server: 'system',
          },
        ]
      : [],
  },
  route: {
    rules: dns
      ? []
      : [
          {
            type: 'logical',
            mode: 'and',
            rules: [
              { inbound: ['mix'] },
              { port: [443] },
              {
                type: 'logical',
                mode: 'or',
                rules: [
                  { rule_set: ['test-set'], invert: true },
                  { domain_suffix: ['example.invalid'] },
                ],
              },
            ],
            action: 'route',
            outbound: 'local',
          },
        ],
    final: 'local',
    rule_set: [
      {
        type: 'inline',
        tag: 'test-set',
        rules: [{ domain_suffix: ['example.test'] }],
      },
    ],
    default_domain_resolver: 'system',
  },
})

import { readFileSync } from 'node:fs'

import { RuleType, RulesetType } from '@/enums/kernel'
import {
  draftRulesetChange,
  inspectRulesets,
  validateFinalRulesets,
  rulesetDeletionImpact,
} from '@/utils/rulesetReferences'

const cases = JSON.parse(
  readFileSync(join(process.cwd(), '../bridge/testdata/ruleset-references.json'), 'utf8'),
)
for (const { name, error, config } of cases) {
  it('shares final reference checks with Go · ' + name, () => {
    if (error) expect(() => validateFinalRulesets(config)).toThrow(error)
    else expect(() => validateFinalRulesets(config)).not.toThrow()
  })
}

for (const dns of [false, true]) {
  const section = dns ? 'dns' : 'route'
  it(
    'renames nested ' + section + ' references and checks real startup',
    async () => {
      const p = restoreProfile(native(dns), 'Test')
      const marker = p.route.rule_set[0]!
      expect(pruneUnusedProfileRulesets(p)).toEqual([])
      expect(profileIssues(p)).toEqual([])
      const before = await gen(p)
      expect(before[section].rules[0]).toMatchObject(native(dns)[section].rules[0]!)
      const edit = draftRulesetChange(p, marker.id, { definition: { ...marker, tag: 'renamed' } })
      expect(edit.references.length).toBe(1)
      expect(edit.references[0]!.path).toContain('rule_set[0]')
      expect(p.route.rule_set[0]!.tag).toBe('test-set')
      edit.apply()
      const after = await gen(p)
      expect(after[section].rules[0]).toEqual(
        JSON.parse(JSON.stringify(before[section].rules[0]).replace('test-set', 'renamed')),
      )
      p.route.rule_set[0]!.tag = 'lost'
      expect(profileIssues(p).map((v) => v.path)).toContain(edit.references[0]!.path)
      await expect(gen(p)).rejects.toThrow(edit.references[0]!.path)
      for (const bin of (process.env.SING_BOX_TEST_BINARIES || '').split(':').filter(Boolean)) {
        const dir = mkdtempSync(join(tmpdir(), 'gsb-rules-'))
        try {
          after.experimental = {}
          after.inbounds[0].listen = '127.0.0.1'
          after.inbounds[0].listen_port = 0
          after.log = { level: 'info' }
          after.route.auto_detect_interface = false
          writeFileSync(join(dir, 'isolated.json'), JSON.stringify(after))
          const launch = spawnSync(bin, ['run', '--disable-color', '-c', 'isolated.json'], {
            cwd: dir,
            encoding: 'utf8',
            timeout: 1100,
            killSignal: 'SIGINT',
          })
          expect(launch.stderr + launch.stdout).toContain('sing-box started')
          if (!dns) {
            after.route.rule_set = []
            writeFileSync(join(dir, 'missing.json'), JSON.stringify(after))
            const check = spawnSync(bin, ['check', '--disable-color', '-c', 'missing.json'], {
              cwd: dir,
              encoding: 'utf8',
              timeout: 3000,
            })
            // Older cores pass this check despite the unresolved reference.
            if (check.status === 0)
              expect(() => validateFinalRulesets(after)).toThrow('missingReference')
            after.route.rule_set = [{ ...before.route.rule_set[0], tag: 'renamed' }]
          }
        } finally {
          rmSync(dir, { recursive: true, force: true })
        }
      }
    },
    20000,
  )
}

it('keeps disabled references, raw extensions, large integers and array positions intact', () => {
  const p = restoreProfile({ ...native(false), dns: native(true).dns }, 'Test')
  const marker = p.route.rule_set[0]!
  const inline = p.route.rules[0]!
  inline.enable = false
  const text =
    '{"domain":"test-set", "extension":{"rule_set":"test-set","n":9007199254740993}, "rules":[{"rule_set":["test-set", "test-set-extra","test-set"],"invert":true}]}'
  inline.payload = text
  p.route.rule_set.push({ ...marker, id: 'alt', tag: 'test-set-extra' })
  const standard = {
    ...inline,
    id: 'ordinary',
    type: RuleType.RuleSet,
    payload: marker.id + ',alt,' + marker.id,
  }
  p.route.rules.push(standard)
  expect(pruneUnusedProfileRulesets(p)).toEqual([])
  const preview = draftRulesetChange(p, marker.id, { definition: { ...marker, tag: 'changed' } })
  expect(preview.references.filter((r) => r.active)).toHaveLength(1)
  expect(inline.payload).toBe(text)
  preview.apply()
  expect(inline.payload).toBe(
    text.replace(
      '["test-set", "test-set-extra","test-set"]',
      '["changed", "test-set-extra","changed"]',
    ),
  )
  expect(standard.payload).toBe(marker.id + ',alt,' + marker.id)
  expect(() => draftRulesetChange(p, marker.id, {})).toThrow('rule_set')
  const change = draftRulesetChange(p, marker.id, { replaceWith: 'alt' })
  p.dns.rules[0]!.enable = false
  expect(() => change.apply()).toThrow('editConflict')
  expect(p.route.rule_set).toHaveLength(2)
  draftRulesetChange(p, marker.id, { replaceWith: 'alt' }).apply()
  expect(p.route.rule_set).toHaveLength(1)
  expect(standard.payload).toBe('alt,alt,alt')
  expect(p.dns.rules[0]!.payload).toContain('test-set-extra')
})

it('does not guess about broken or excessively deep expressions during cleanup', () => {
  const p = restoreProfile(native(false), 'Test')
  const row = p.route.rules[0]!
  for (const payload of ['{', '{"rules":{}}', '{"rules":['.repeat(70) + '{}' + ']}'.repeat(70)]) {
    row.payload = payload
    row.enable = false
    expect(inspectRulesets(p).uncertain).toBe(true)
    expect(pruneUnusedProfileRulesets(p)).toEqual([])
    expect(p.route.rule_set).toHaveLength(1)
    expect(profileIssues(p)).toEqual([])
    row.enable = true
    expect(profileIssues(p)[0]?.path).toBe('route.rules[0]')
  }
})

it('protects library entries referenced via local IDs, including disabled inline matches', () => {
  const p = restoreProfile(native(true), 'Test')
  Object.assign(p.route.rule_set[0]!, { type: RulesetType.Local, path: 'local-id' })
  p.dns.rules[0]!.enable = false
  expect(rulesetDeletionImpact(p, 'local-id').blocked).toBe(true)
  p.route.rule_set[0]!.native_path = 'local-id'
  expect(rulesetDeletionImpact(p, 'local-id').removed.size).toBe(0)
})

it('defers plugin-provided tags and validates the transformed document', async () => {
  const p = restoreProfile(native(false), 'Test')
  const def = p.route.rule_set.pop()!
  p.mixin.config = JSON.stringify({ route: { rule_set: native(false).route.rule_set } })
  expect(inspectRulesets(p).problems[0]?.deferred).toBe(true)
  expect(profileIssues(p)).toEqual([])
  const config = await generateConfig(p, {
    enableScriptProcessing: false,
    enablePluginProcessing: false,
  })
  expect(config.route.rule_set[0].tag).toBe(def.tag)
  await expect(gen(p)).rejects.toThrow('missingReference')
})

it('applies to current rows if the same draft was rehydrated while a preview was open', () => {
  const profile = restoreProfile({ ...native(false), dns: native(true).dns }, 'Test')
  const def = profile.route.rule_set[0]!
  const draft = draftRulesetChange(profile, def.id, { definition: { ...def, tag: 'current' } })
  const original = profile.route
  profile.route = JSON.parse(JSON.stringify(profile.route))
  profile.dns = JSON.parse(JSON.stringify(profile.dns))
  draft.apply()
  expect(profile.route.rule_set[0]?.tag).toBe('current')
  expect(profile.route.rules[0]?.payload).toContain('current')
  expect(profile.dns.rules[0]?.payload).toContain('current')
  expect(original.rule_set[0]?.tag).toBe('test-set')
  expect(original.rules[0]?.payload).not.toContain('current')
  expect(inspectRulesets(profile).problems).toEqual([])
  expect(() => draft.apply()).toThrow('editConflict')
  profile.route.rule_set.push(
    { ...def, id: 'duplicate', tag: 'one' },
    { ...def, id: 'duplicate', tag: 'two' },
  )
  expect(() => draftRulesetChange(profile, def.id, { replaceWith: 'duplicate' })).toThrow(
    'ambiguousReference',
  )
})

const profileWithTunSets = () => {
  const base = native(false)
  return restoreProfile(
    {
      ...base,
      inbounds: [
        {
          type: 'tun',
          tag: 'routes',
          address: ['172.19.0.1/30'],
          auto_route: true,
          route_address_set: ['test-set', 'other', 'test-set'],
          route_exclude_address_set: 'test-set',
          extra: { route_address_set: 'test-set' },
        },
      ],
      route: {
        ...base.route,
        rules: [],
        rule_set: ['test-set', 'other'].map((tag) => ({
          type: 'inline',
          tag,
          rules: [{ ip_cidr: ['192.0.2.0/24'] }],
        })),
      },
    },
    'TUN address sets',
  )
}

it('keeps TUN-only rule sets and rewrites every scalar and list reference before generation', async () => {
  const p = profileWithTunSets()
  const def = p.route.rule_set[0]!
  const entry = p.inbounds[0]!
  expect(pruneUnusedProfileRulesets(p)).toEqual([])
  expect(profileIssues(p)).toEqual([])
  const edit = draftRulesetChange(p, def.id, { definition: { ...def, tag: 'renamed' } })
  expect(edit.references.map((ref) => ref.path)).toEqual([
    'inbounds[0].route_address_set[0]',
    'inbounds[0].route_address_set[2]',
    'inbounds[0].route_exclude_address_set',
  ])
  expect(() => draftRulesetChange(p, def.id, {})).toThrow('inbounds[0].route_address_set')
  edit.apply()
  expect(entry.native!.extra.route_address_set).toBe('test-set')
  delete entry.native!.extra
  const data = await gen(p)
  expect(data.inbounds[0].route_address_set).toEqual(['renamed', 'other', 'renamed'])
  expect(data.inbounds[0].route_exclude_address_set).toBe('renamed')
  validateFinalRulesets(data)
  for (const bin of (process.env.SING_BOX_TEST_BINARIES || '').split(':').filter(Boolean)) {
    const dir = mkdtempSync(join(tmpdir(), 'gsb-tun-check-'))
    try {
      writeFileSync(join(dir, 'config.json'), JSON.stringify(data))
      const check = spawnSync(bin, ['check', '--disable-color', '-c', 'config.json', '-D', dir], {
        cwd: dir,
        encoding: 'utf8',
        timeout: 5000,
      })
      expect(check.status, check.stderr).toBe(0)
    } finally {
      rmSync(dir, { recursive: true, force: true })
    }
  }
  draftRulesetChange(p, def.id, { replaceWith: p.route.rule_set[1]!.id }).apply()
  expect(entry.native!.route_address_set).toEqual(['other', 'other', 'other'])
  expect(entry.native!.route_exclude_address_set).toBe('other')
})

it('guards disabled TUN references, library deletion and stale previews', async () => {
  const p = profileWithTunSets()
  const def = p.route.rule_set[0]!
  const entry = p.inbounds[0]!
  Object.assign(def, { type: RulesetType.Local, path: 'asset', native_path: undefined })
  const draft = draftRulesetChange(p, def.id, { definition: { ...def, tag: 'renamed' } })
  entry.enable = false
  expect(() => draft.apply()).toThrow('editConflict')
  expect(def.tag).toBe('test-set')
  expect(rulesetDeletionImpact(p, 'asset')).toMatchObject({
    blocked: true,
    affected: 1,
    disabled: 0,
  })
  expect(pruneUnusedProfileRulesets(p)).toEqual([])
  entry.native!.route_address_set = ['lost']
  expect(profileIssues(p)).toEqual([])
  entry.enable = true
  expect(profileIssues(p)).toContainEqual(
    expect.objectContaining({ section: 'inbounds', path: 'inbounds[0].route_address_set[0]' }),
  )
  Object.assign(entry.tun!, { route_address_set: 'test-set' })
  expect(profileIssues(p)).toEqual([])
  draftRulesetChange(p, def.id, { definition: { ...def, tag: 'new-tag' } }).apply()
  expect((entry.tun as Recordable).route_address_set).toBe('new-tag')
  expect(entry.native!.route_address_set).toEqual(['lost'])
  entry.native!.route_exclude_address_set = [42]
  expect(inspectRulesets(p).uncertain).toBe(true)
  expect(() => draftRulesetChange(p, def.id, { replaceWith: p.route.rule_set[1]!.id })).toThrow(
    'invalidInline',
  )
})
