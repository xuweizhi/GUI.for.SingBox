<script setup lang="ts">
import { computed, ref, shallowRef, onScopeDispose, onMounted, watch } from 'vue'
import { useI18n } from 'vue-i18n'

import { ReadFile } from '@/bridge'
import {
  DefaultTestURL,
  DefaultTestTimeout,
  NodeGroupsFilePath,
  SubscribesFilePath,
} from '@/constant/app'
import {
  useNodeGroupsStore,
  useProfilesStore,
  useSubscribesStore,
  useKernelApiStore,
  useAppSettingsStore,
} from '@/stores'
import { readOptionalText, revisionOf, useResourceVersions } from '@/stores/resourceVersions'
import { confirm, deepClone, modal, message } from '@/utils'
import { resolveNodeGroup, nodeGroupNodeKey } from '@/utils/nodeGroup'
import { inspectNodes, inspectionReport, type Finding } from '@/utils/nodeInspection'
import { subscriptionNodeKey } from '@/utils/nodePreferences'
import { downloadLocal } from '@/utils/nodeShare'
import { latencyContext } from '@/views/HomeView/nodeHealth'
import { nodeLatencyScheduler, type LatencyTaskHandle } from '@/views/HomeView/nodeLatencyScheduler'
import NodeGroupForm from '@/views/NodeGroupsView/components/NodeGroupForm.vue'

import ProxiesView from './ProxiesView.vue'

const props = defineProps<{ ids: string[] }>()
const { t } = useI18n()
const groups = useNodeGroupsStore(),
  profiles = useProfilesStore(),
  store = useSubscribesStore(),
  kernel = useKernelApiStore(),
  settings = useAppSettingsStore(),
  resources = useResourceVersions()
const subs = computed(() => store.subscribes.filter((s) => props.ids.includes(s.id)))
const byId = computed(() => new Map(subs.value.map((s) => [s.id, s])))
const nodes = computed(
  () =>
    new Map(
      subs.value.flatMap((s) => s.proxies.map((n) => [nodeGroupNodeKey(s.id, n.id), n] as const)),
    ),
)
const node = (r: Finding) => nodes.value.get(nodeGroupNodeKey(r.subscriptionId, r.nodeId || ''))
const name = (id: string) => byId.value.get(id)?.name || '—'
const relatedName = (key: string) => {
  const [sid, id] = JSON.parse(key)
  return name(sid) + ' · ' + nodes.value.get(nodeGroupNodeKey(sid, id))?.tag
}
const findings = shallowRef<Finding[]>([]),
  done = ref(0),
  busy = ref(false),
  stale = ref(false),
  stopped = ref(false)
const sid = ref(''),
  type = ref(''),
  code = ref(''),
  page = ref(0)
const types = computed(() => [...new Set([...nodes.value.values()].map((n) => n.type))])
const codes = computed(() => [...new Set(findings.value.map((r) => r.code))])
const filtered = computed(() =>
  findings.value.filter(
    (r) =>
      (!sid.value || sid.value === r.subscriptionId) &&
      (!type.value || type.value === node(r)?.type) &&
      (!code.value || code.value === r.code),
  ),
)
const rows = computed(() => filtered.value.slice(page.value * 50, page.value * 50 + 50))
watch([sid, type, code], () => (page.value = 0))
let controller = new AbortController(),
  task: LatencyTaskHandle | undefined,
  expected: Record<string, string> = {}
function cancel() {
  controller.abort()
  task?.cancel()
  busy.value = false
  stopped.value = true
}
onScopeDispose(cancel)
watch(
  () => [resources.versions[NodeGroupsFilePath], resources.versions[SubscribesFilePath]],
  () => {
    cancel()
    stale.value = true
  },
)
async function current() {
  const signal = controller.signal
  try {
    for (const [path, digest] of Object.entries(expected)) {
      if (signal.aborted) return false
      if (revisionOf(await readOptionalText(path)) !== digest) throw new Error()
    }
    return !signal.aborted
  } catch {
    if (!signal.aborted) stale.value = true
    return false
  }
}
async function scan() {
  cancel()
  controller = new AbortController()
  const signal = controller.signal
  busy.value = true
  stale.value = stopped.value = false
  done.value = page.value = 0
  code.value = ''
  findings.value = []
  expected = { ...resources.versions }
  try {
    if (!(await current())) return
    const result = await inspectNodes(subs.value, ReadFile, signal, (count) => (done.value = count))
    if (signal.aborted) return
    Object.assign(expected, result.revisions)
    if (await current()) findings.value = result.findings
  } catch {
    if (!signal.aborted) stale.value = true
  } finally {
    if (!signal.aborted) busy.value = false
  }
}
onMounted(scan)

const memberships = computed(() => {
  const index = new Map<string, { group: App.NodeGroup; active: boolean; pinned: boolean }[]>()
  for (const group of groups.nodeGroups) {
    const active = new Set(resolveNodeGroup(group, store.subscribes).nodes.map((n) => n.key))
    const pins = new Set(
      group.pinned_members?.map((m) => nodeGroupNodeKey(m.subscription_id, m.node_id)),
    )
    const keys = new Set([
      ...active,
      ...pins,
      ...(group.excluded_members ?? []).map((m) => nodeGroupNodeKey(m.subscription_id, m.node_id)),
    ])
    for (const key of keys) {
      const entries = index.get(key) ?? []
      entries.push({ group, active: active.has(key), pinned: pins.has(key) })
      index.set(key, entries)
    }
  }
  return index
})
function refs(r: Finding) {
  const prefs = settings.app.nodePreferences,
    key = subscriptionNodeKey(r.subscriptionId, r.nodeId || '')
  return [
    prefs.favorites.includes(key) ? t('inspection.favorite') : '',
    prefs.recent.includes(key) ? t('inspection.recent') : '',
    ...profiles.profiles.flatMap((p) =>
      p.outbounds
        .filter((o) =>
          o.outbounds.some(
            (m) =>
              (m.type === r.subscriptionId && m.id === r.nodeId) ||
              (m.type === 'Subscription' && m.id === r.subscriptionId),
          ),
        )
        .map((o) => p.name + ' / ' + o.tag),
    ),
  ]
    .filter(Boolean)
    .join(' · ')
}
function dependencies(id: string) {
  return [
    ...groups.getDependencies(id).map((d) => d.profileName + ' / ' + d.outboundName),
    ...groups.getPreProxyDependents(id).map((g) => g.name),
  ].join(' · ')
}
async function locate(r: Finding, group?: App.NodeGroup) {
  if (!(await current())) return
  if (group)
    return modal({ title: group.name, size: 'lg' })
      .setContent(NodeGroupForm, { id: group.id })
      .open()
  const sub = byId.value.get(r.subscriptionId)
  if (sub)
    modal({ title: sub.name, width: '90', height: '90' })
      .setContent(ProxiesView, { sub, initialNodeId: r.nodeId, initialTag: node(r)?.tag })
      .open()
}
async function exclude(r: Finding, group: App.NodeGroup, pinned: boolean) {
  const next = deepClone(group)
  try {
    await confirm(
      'inspection.exclude',
      t(pinned ? 'inspection.unpin' : 'inspection.confirm', [
        node(r)?.tag,
        group.name,
        dependencies(group.id),
      ]),
    )
  } catch {
    return
  }
  if (!(await current())) return
  next.pinned_members = next.pinned_members?.filter(
    (m) => m.subscription_id !== r.subscriptionId || m.node_id !== r.nodeId,
  )
  ;(next.excluded_members ??= []).push({
    subscription_id: r.subscriptionId,
    node_id: r.nodeId!,
    last_known_tag: node(r)!.tag,
  })
  try {
    await groups.excludeInspectedNode(next, expected)
    message.success('common.success')
  } catch {
    stale.value = true
  }
}
async function retest(r: Finding) {
  if (!(await current())) return
  const version = kernel.subscriptionVersion(r.subscriptionId)
  const names = Object.keys(kernel.proxies).filter(
    (tag) => kernel.getNodePreferenceKey(tag) === subscriptionNodeKey(r.subscriptionId, r.nodeId!),
  )
  if (
    !version ||
    version !== byId.value.get(r.subscriptionId)?.lastDiff?.version ||
    !names.length ||
    kernel.restarting ||
    kernel.stopping
  )
    return message.info('inspection.unavailable')
  task?.cancel()
  task = nodeLatencyScheduler.submit({
    probeContext: latencyContext(kernel),
    nodes: names,
    url: settings.app.kernel.testUrl || DefaultTestURL,
    timeout: settings.app.kernel.testTimeout || DefaultTestTimeout,
    concurrency: 2,
  })
  const signal = controller.signal
  const result = await task.done
  if (!signal.aborted) message.info(t('batch.checkResult', [result.success, result.failure, 0, 0]))
}
const report = async () => {
  if (await current()) downloadLocal('inspection.json', inspectionReport(filtered.value))
}
</script>
<template>
  <div class="h-full flex flex-col gap-8">
    <div class="flex flex-wrap gap-8 items-center">
      <strong>{{ t('inspection.count', [done, filtered.length]) }}</strong>
      <Button v-if="busy" @click="cancel">{{ t('common.cancel') }}</Button>
      <Button v-else @click="scan">{{ t('inspection.scan') }}</Button>
      <Button :disabled="busy || stale || !filtered.length" @click="report">{{
        t('inspection.report')
      }}</Button>
    </div>
    <span class="text-muted">{{ t('inspection.hint') }}</span>
    <strong v-if="stale">{{ t('inspection.stale') }}</strong>
    <template v-else-if="!busy && !stopped">
      <div class="flex flex-wrap gap-8">
        <Select
          v-model="sid"
          :options="[
            { label: 'workspace.all', value: '' },
            ...subs.map((s) => ({ label: s.name, value: s.id })),
          ]"
        />
        <Select
          v-model="type"
          :options="[
            { label: 'workspace.all', value: '' },
            ...types.map((v) => ({ label: v, value: v })),
          ]"
        />
        <Select
          v-model="code"
          :options="[
            { label: 'workspace.all', value: '' },
            ...codes.map((v) => ({ label: 'inspection.' + v, value: v })),
          ]"
        />
        <Button :disabled="!page" @click="page--">‹</Button>{{ page + 1 }} /
        {{ Math.max(1, Math.ceil(filtered.length / 50))
        }}<Button :disabled="filtered.length <= (page + 1) * 50" @click="page++">›</Button>
      </div>
      <div class="overflow-y-auto flex flex-col gap-8">
        <section v-for="(r, i) in rows" :key="i" class="surface-inset p-12 flex flex-col gap-6">
          <strong
            >{{ t('inspection.' + r.severity) }} · {{ name(r.subscriptionId) }} ·
            {{ node(r)?.tag }}</strong
          >
          <span>{{ t('inspection.' + r.code) }} {{ r.field }}</span>
          <details v-if="r.relatedIds">
            <summary>{{ t('inspection.diff') }} ({{ r.relatedIds.length }})</summary>
            <div class="flex flex-wrap gap-8">
              <span v-for="field in r.comparison" :key="field.name"
                >{{ field.name }} ·
                {{ t(field.different ? 'inspection.different' : 'inspection.equal') }}</span
              >
            </div>
            {{ t('inspection.fields') }}
            <div v-for="key in r.relatedIds.slice(0, 50)" :key="key">{{ relatedName(key) }}</div>
            <span v-if="r.relatedIds.length > 50">{{ t('inspection.previewLimit') }}</span>
          </details>
          <template v-if="r.nodeId">
            <div class="flex flex-wrap items-center gap-8">
              <Button size="small" @click="locate(r)">{{ t('inspection.locate') }}</Button>
              <Button size="small" @click="retest(r)">{{ t('inspection.retest') }}</Button>
              {{ refs(r) }}
            </div>
            <div
              v-for="g in memberships.get(nodeGroupNodeKey(r.subscriptionId, r.nodeId))"
              :key="g.group.id"
              class="flex flex-wrap gap-8 items-center"
            >
              <Button type="link" @click="locate(r, g.group)">{{ g.group.name }}</Button>
              {{ g.pinned ? t('inspection.pinned') : !g.active ? t('inspection.excluded') : '' }}
              {{ dependencies(g.group.id) }}
              <Button
                v-if="r.canExclude && g.active && g.group.mode === 'filter'"
                size="small"
                @click="exclude(r, g.group, g.pinned)"
                >{{ t('inspection.exclude') }}</Button
              >
            </div>
          </template>
        </section>
      </div>
    </template>
  </div>
</template>
