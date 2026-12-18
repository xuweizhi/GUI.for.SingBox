import { defineStore } from 'pinia'
import { ref } from 'vue'

import {
  AbsolutePath,
  ReadFile,
  WriteFile,
  CopyFile,
  Download,
  HttpGet,
  FileExists,
  FileSHA256,
  RemoveFile,
} from '@/bridge'
import { ProfilesFilePath, RulesetHubFilePath, RulesetsFilePath } from '@/constant/app'
import { EmptyRuleSet } from '@/constant/kernel'
import { RulesetFormat, RuleType } from '@/enums/kernel'
import i18n from '@/lang'
import {
  asyncPool,
  deepClone,
  stringifyNoFolding,
  eventBus,
  ignoredError,
  isValidRulesJson,
  migrateRulesets,
  omitArray,
} from '@/utils'
import { withConfigMutation, parseResourceList } from '@/utils/configPersistence'
import { rulesetDeletionImpact } from '@/utils/rulesetReferences'

import { useProfilesStore } from './profiles'
import {
  readOptionalText,
  revisionOf,
  useResourceVersions,
  type ResourceSource,
} from './resourceVersions'

export const useRulesetsStore = defineStore('rulesets', () => {
  const resources = useResourceVersions()
  const rulesets = ref<App.RuleSet[]>([])
  const rulesetHub = ref<App.RulesetHub>({ geosite: '', geoip: '', list: [] })

  const setupRulesets = async () => {
    const data = await readOptionalText(RulesetsFilePath)
    rulesets.value = parseResourceList(data)
    resources.track(RulesetsFilePath, data)

    await migrateRulesets(rulesets.value, saveRulesets)

    const list = await ignoredError(ReadFile, RulesetHubFilePath)
    if (list) {
      try {
        const cached = JSON.parse(list)
        if (Array.isArray(cached?.list)) rulesetHub.value = cached
      } catch (error) {
        console.warn('Invalid ruleset hub cache:', error)
      }
    }
  }

  const metadata = (items: App.RuleSet[]) => ({
    path: RulesetsFilePath,
    content: stringifyNoFolding(omitArray(items, ['updating'])),
  })
  const saveRulesets = () =>
    withConfigMutation(() => resources.saveResource(metadata(rulesets.value)))

  const reloadFromDisk = (options: { emitChanges?: boolean } = {}) =>
    withConfigMutation(async () => {
      const data = await readOptionalText(RulesetsFilePath)
      rulesets.value = parseResourceList(data)
      resources.track(RulesetsFilePath, data)
      if (options.emitChanges) eventBus.emit('rulesetsChange', undefined)
    })

  const persistLocalRuleset = async (rule: App.RuleSet, content: string, revision?: string) => {
    if (rule.format !== RulesetFormat.Source) throw new Error('Only source rulesets can be edited')
    let data: { version: number; rules: Record<string, unknown>[] }
    try {
      data = JSON.parse(content)
    } catch {
      throw new Error('Not a valid ruleset data')
    }
    if (
      !data ||
      !Number.isInteger(data.version) ||
      data.version < 1 ||
      !Array.isArray(data.rules) ||
      data.rules.some((item) => !item || typeof item !== 'object' || Array.isArray(item))
    ) {
      throw new Error('Not a valid ruleset data')
    }
    const index = rulesets.value.findIndex((item) => item.id === rule.id)
    const count = data.rules.reduce(
      (sum, item) =>
        sum +
        Object.values(item).reduce<number>(
          (total, value) => total + (Array.isArray(value) ? value.length : 1),
          0,
        ),
      0,
    )
    const nextRule = { ...rule, count, updateTime: Date.now() }
    const next = [...rulesets.value]
    next.splice(index < 0 ? next.length : index, index < 0 ? 0 : 1, nextRule)
    await resources.saveResource(metadata(next), {
      path: rule.path,
      content,
      revision: revision ?? revisionOf(await readOptionalText(rule.path)),
    })
    rulesets.value = next
    eventBus.emit('rulesetChange', { id: rule.id })
  }

  const saveLocalRuleset = (
    id: string,
    content: string,
    opened?: { path: string; revision: string },
  ) =>
    withConfigMutation(async () => {
      const rule = getRulesetById(id)
      if (!rule) throw new Error(`${id} Not Found`)
      if (opened && opened.path !== rule.path) throw new Error('Ruleset changed during editing')
      await persistLocalRuleset(rule, content, opened?.revision)
    })

  const appendRules = (id: 'direct' | 'reject' | 'proxy', payloads: Recordable[]) =>
    withConfigMutation(async () => {
      if (!payloads.length) return
      const rule = getRulesetById(id) ?? {
        id,
        name: id,
        updateTime: 0,
        type: 'Manual',
        format: RulesetFormat.Source,
        url: '',
        path: `data/rulesets/${id}.json`,
        count: 0,
        disabled: false,
      }
      const raw = await readOptionalText(rule.path)
      const data = raw === undefined ? { version: 1, rules: [] } : JSON.parse(raw)
      if (!Array.isArray(data.rules)) throw new Error('Not a valid ruleset data')
      const getOrCreateRule = (field: string) => {
        // Restrict in-place changes to standalone rules of the exact same kind.
        const existing = data.rules.find(
          (entry: Recordable) =>
            entry &&
            typeof entry === 'object' &&
            !Array.isArray(entry) &&
            Object.keys(entry).length === 1 &&
            Object.hasOwn(entry, field),
        )
        if (existing) return existing
        const created: Recordable = {}
        data.rules.push(created)
        return created
      }
      for (const payload of payloads) {
        for (const key of ['domain', 'ip_cidr', 'domain_suffix']) {
          if (payload[key]) {
            const target = getOrCreateRule(key)
            target[key] = [...new Set([target[key] ?? [], payload[key]].flat())]
          }
        }
        if (payload.process_path) {
          const target = getOrCreateRule('process_path')
          target.process_path = [
            ...new Set([target.process_path ?? [], payload.process_path].flat()),
          ]
        }
      }
      await persistLocalRuleset(rule, JSON.stringify(data, null, 2), revisionOf(raw))
    })

  const addRuleset = (r: App.RuleSet) =>
    withConfigMutation(async () => {
      const next = [...rulesets.value, r]
      await resources.saveResource(metadata(next))
      rulesets.value = next
    })

  const deletionVersion = () =>
    JSON.stringify([useProfilesStore().getRevision(), resources.versions[RulesetsFilePath]])
  const deleteRuleset = (id: string, expectedVersion?: string) =>
    withConfigMutation(async () => {
      if (!getRulesetById(id)) return
      if (expectedVersion && expectedVersion !== deletionVersion())
        throw new Error('Ruleset references changed')
      const next = rulesets.value.filter((item) => item.id !== id)
      const profiles = useProfilesStore()
      const affected: string[] = []
      const updated = profiles.profiles.map((profile) => {
        const { removed, blocked } = rulesetDeletionImpact(profile, id)
        if (blocked) throw new Error('Ruleset references require review · ' + profile.name)
        if (!removed.size) return profile
        affected.push(profile.id)
        const copy = deepClone(profile)
        copy.route.rule_set = copy.route.rule_set.filter((item) => !removed.has(item.id))
        for (const rule of [...copy.route.rules, ...copy.dns.rules]) {
          if (rule.type !== RuleType.RuleSet) continue
          rule.payload = rule.payload
            .split(',')
            .filter((key) => !removed.has(key.trim()))
            .join(',')
          if (!rule.payload) rule.enable = false
        }
        return copy
      })
      // Check the profile revision even if this page sees no references.
      const file = metadata(next)
      if (affected.length) {
        await profiles.writeProfiles(updated, [file])
        profiles.profiles = updated
      } else {
        await resources.write(file.path, file.content, {
          [ProfilesFilePath]: profiles.getRevision(),
        })
      }
      rulesets.value = next
      for (const profileId of affected) eventBus.emit('profileChange', { id: profileId })
      eventBus.emit('rulesetChange', { id })
    })

  const editRuleset = (id: string, r: App.RuleSet) =>
    withConfigMutation(async () => {
      if (!getRulesetById(id)) throw new Error('Ruleset not found')
      const next = rulesets.value.map((item) => (item.id === id ? r : item))
      await resources.saveResource(metadata(next))
      rulesets.value = next
      eventBus.emit('rulesetChange', { id })
    })

  const updateRuleset = async (id: string) => {
    const rule = rulesets.value.find((item) => item.id === id)
    if (!rule) throw new Error(id + ' Not Found')
    if (rule.disabled) throw new Error(rule.name + ' Disabled')
    if (rule.updating) throw new Error(rule.name + ' is already updating')
    rule.updating = true
    const snapshot = { ...rule }
    const stage = Array.from(crypto.getRandomValues(new Uint8Array(32)), (n) =>
      n.toString(16).padStart(2, '0'),
    ).join('')
    const temp = snapshot.path + '.update-' + stage
    let staged = false
    let source: string | undefined
    try {
      const revision =
        snapshot.format === RulesetFormat.Binary
          ? (await FileExists(snapshot.path))
            ? await FileSHA256(snapshot.path)
            : 'missing'
          : revisionOf(await readOptionalText(snapshot.path))
      if (snapshot.format === RulesetFormat.Source && snapshot.type === 'Http') {
        const { body } = await HttpGet(snapshot.url)
        source = typeof body === 'string' ? body : JSON.stringify(body)
      } else if (snapshot.format === RulesetFormat.Binary) {
        if (snapshot.type === 'Http') {
          await Download(snapshot.url, temp)
          staged = true
        } else if (snapshot.type === 'File' && snapshot.url !== snapshot.path) {
          const [sourcePath, targetPath] = await Promise.all(
            [snapshot.url, snapshot.path].map(AbsolutePath),
          )
          if (sourcePath !== targetPath) {
            await CopyFile(snapshot.url, temp)
            staged = true
          }
        }
      }
      await withConfigMutation(async () => {
        const current = rulesets.value.find((item) => item.id === id)
        if (
          current !== rule ||
          current.disabled ||
          current.type !== snapshot.type ||
          current.path !== snapshot.path ||
          current.url !== snapshot.url ||
          current.format !== snapshot.format
        ) {
          throw new Error('Ruleset changed during update')
        }
        let count = rule.count
        let file: ResourceSource | undefined
        if (staged)
          file = { path: rule.path, content: '', revision, stage, digest: await FileSHA256(temp) }
        else if (rule.format === RulesetFormat.Binary) {
          if (rule.type !== 'File' || revision === 'missing') throw new Error('SRS_UNAVAILABLE')
          file = { path: rule.path, content: '', revision, digest: revision }
        }
        if (rule.format === RulesetFormat.Source) {
          let write = rule.type !== 'Manual' && rule.url !== rule.path
          if (rule.type === 'File') source = await ReadFile(rule.url)
          if (rule.type === 'Manual') {
            write = !(await FileExists(rule.path))
            source = write ? JSON.stringify(EmptyRuleSet) : await ReadFile(rule.path)
          }
          if (!source || !isValidRulesJson(source)) throw new Error('Not a valid ruleset data')
          const data = JSON.parse(source)
          count = data.rules.reduce(
            (total: number, item: Record<string, unknown>) =>
              total +
              Object.values(item).reduce<number>(
                (n, v) => n + (Array.isArray(v) ? v.length : 1),
                0,
              ),
            0,
          )
          if (write) file = { path: rule.path, content: JSON.stringify(data, null, 2), revision }
        }
        const updateTime = Date.now()
        const next = rulesets.value.map((item) =>
          item === rule ? { ...item, count, updateTime } : item,
        )
        await resources.saveResource(metadata(next), file)
        Object.assign(rule, { count, updateTime })
        eventBus.emit('rulesetChange', { id })
      })
      return `Ruleset [${rule.name}] updated successfully.`
    } catch (error) {
      const code = String(error instanceof Error ? error.message : error).match(
        /\bSRS_(?:INVALID|CHANGED|UNAVAILABLE|LIMIT|ROLLBACK)\b/,
      )?.[0]
      if (code && snapshot.format === RulesetFormat.Binary)
        throw new Error(i18n.global.t('rulesets.' + code))
      throw error
    } finally {
      rule.updating = false
      const current = getRulesetById(id)
      if (current) current.updating = false
      if (staged) await RemoveFile(temp).catch(() => undefined)
    }
  }

  const updateRulesets = async () => {
    const result = await asyncPool(
      5,
      rulesets.value.filter((item) => !item.disabled),
      async ({ id, name }) => {
        try {
          return { ok: true, id, name, result: await updateRuleset(id) }
        } catch (error) {
          return {
            ok: false,
            id,
            name,
            result: `Failed to update rule-set [${name}]. Reason: ${error}`,
          }
        }
      },
    )
    return result.flatMap((item) => (item.ok && item.value ? [item.value] : []))
  }

  const rulesetHubLoading = ref(false)
  const updateRulesetHub = async () => {
    rulesetHubLoading.value = true
    try {
      const { body } = await HttpGet<string>(
        'https://github.com/GUI-for-Cores/Ruleset-Hub/releases/download/latest/sing-full.json',
      )
      const next = typeof body === 'string' ? JSON.parse(body) : body
      if (!Array.isArray(next?.list)) throw new Error('Invalid ruleset hub')
      await WriteFile(RulesetHubFilePath, JSON.stringify(next))
      rulesetHub.value = next
    } finally {
      rulesetHubLoading.value = false
    }
  }

  const getRulesetById = (id: string) => rulesets.value.find((v) => v.id === id)

  return {
    rulesets,
    setupRulesets,
    saveRulesets,
    saveLocalRuleset,
    appendRules,
    reloadFromDisk,
    addRuleset,
    editRuleset,
    deleteRuleset,
    deletionVersion,
    updateRuleset,
    updateRulesets,
    getRulesetById,

    rulesetHub,
    rulesetHubLoading,
    updateRulesetHub,
  }
})
