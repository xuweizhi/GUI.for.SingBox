<script setup lang="ts">
import { computed, onScopeDispose, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'

import { SubscriptionProbeTargets } from '@/bridge/browser/go/bridge/App'

import { DefaultConcurrencyLimit, DefaultTestTimeout, DefaultTestURL } from '@/constant/app'
import { RequestProxyMode } from '@/enums/app'
import {
  useSubscribesStore,
  useWebuiAuthStore,
  useKernelApiStore,
  useAppSettingsStore,
  useProfilesStore,
} from '@/stores'
import {
  retryTargets,
  skipReason,
  type BatchReport,
  type BatchPhase,
  type BatchItem,
} from '@/utils/subscriptionBatch'
import { latencyContext } from '@/views/HomeView/nodeHealth'
import { nodeLatencyScheduler, type LatencyTaskHandle } from '@/views/HomeView/nodeLatencyScheduler'

const props = defineProps<{
  visible: App.Subscription[]
  selecting: boolean
  applicationStatus: (s: App.Subscription) => string
}>()
const selected = defineModel<string[]>({ required: true })
const emit = defineEmits<{ edit: [id: string]; saveWorkflow: [] }>()
const { t } = useI18n()
const store = useSubscribesStore()
const auth = useWebuiAuthStore()
const settings = useAppSettingsStore()
const kernel = useKernelApiStore()
const profiles = useProfilesStore()
const mode = ref<'inherit' | App.RequestProxyMode>('inherit')
const modes = [
  { value: 'inherit', label: 'batch.inherit' },
  { value: RequestProxyMode.None, label: 'subscribes.updateDirect' },
  { value: RequestProxyMode.System, label: 'subscribes.updateSystemProxy' },
  { value: RequestProxyMode.Kernel, label: 'subscribes.updateKernelProxy' },
]
const open = ref(false)
const busy = ref(false)
const phase = ref<BatchPhase>('preparing')
const count = ref('')
const report = ref<BatchReport>()
const failed = computed(() => (report.value ? retryTargets(report.value) : []))
const saved = computed(() => report.value?.items.filter((item) => item.diff).length ?? 0)
const skipped = computed(
  () => report.value?.items.filter((item) => item.state === 'skipped').length ?? 0,
)
const needsReview = computed(() =>
  report.value?.items.some((item) =>
    ['unknown', 'conflict', 'rollback'].includes(item.reason ?? ''),
  ),
)
const invalid = computed(() =>
  selected.value.flatMap((id) => {
    const reason = skipReason(store.getSubscribeById(id))
    return reason ? [{ id, reason }] : []
  }),
)
const available = computed(() => selected.value.length - invalid.value.length)
const hidden = computed(() => {
  const visible = new Set(props.visible.map((s) => s.id))
  return selected.value.filter((id) => !visible.has(id)).length
})
function selectVisible() {
  selected.value = [
    ...new Set([
      ...selected.value,
      ...props.visible.filter((s) => !skipReason(s)).map((s) => s.id),
    ]),
  ]
}
const nameOf = (id: string) => store.getSubscribeById(id)?.name || id
function edit(id: string) {
  open.value = false
  emit('edit', id)
}
function status(item: BatchItem) {
  const sub = store.getSubscribeById(item.id)
  if (!sub || sub.lastDiff?.version !== item.diff?.version) return 'unknown'
  return props.applicationStatus(sub)
}

let lastMode: App.RequestProxyMode | undefined
const warning = ref('')
async function run(retry = false) {
  if (busy.value || checking.value || needsReview.value) return
  const ids = retry ? [...failed.value] : [...selected.value]
  if (!ids.length) return
  if (!retry) lastMode = mode.value === 'inherit' ? undefined : mode.value
  busy.value = true
  open.value = true
  warning.value = ''
  checkMessage.value = ''
  report.value = undefined
  phase.value = 'preparing'
  count.value = '0 / ' + ids.length
  const session = auth.sessionRevision
  const current = () => session === auth.sessionRevision
  try {
    if (retry) {
      try {
        await store.reloadFromDisk()
      } catch {
        warning.value = t('batch.review')
        return
      }
      if (!current()) return
    }
    const result = await store.updateSelected(
      ids,
      lastMode,
      (stage, completed, total) => {
        phase.value = stage
        count.value = completed + ' / ' + total
      },
      current,
    )
    if (current()) report.value = result
  } catch {
    warning.value = t('batch.reason.unknown')
  } finally {
    busy.value = false
  }
}
async function reload() {
  busy.value = true
  try {
    await store.reloadFromDisk()
    warning.value = ''
    report.value = undefined
    open.value = false
  } catch {
    warning.value = t('batch.review')
  } finally {
    busy.value = false
  }
}

const versions = computed(() =>
  Object.fromEntries(
    (report.value?.items ?? []).flatMap((item) =>
      item.diff && (item.diff.added.length || item.diff.changed.length)
        ? [[item.id, item.diff.version]]
        : [],
    ),
  ),
)
const checking = ref(false)
const checkMessage = ref('')
let generation = 0
let task: LatencyTaskHandle | undefined
function cancelChecks() {
  generation++
  task?.cancel()
  task = undefined
  if (checking.value) checkMessage.value = t('batch.cancelled')
  checking.value = false
}
watch(
  () => [
    kernel.pid,
    kernel.running,
    kernel.restarting,
    kernel.stopping,
    profiles.currentProfile?.id,
    auth.sessionRevision,
  ],
  cancelChecks,
)
onScopeDispose(cancelChecks)
async function checkChanges() {
  if (checking.value || busy.value) return
  const n = ++generation
  checking.value = true
  checkMessage.value = ''
  try {
    if (!kernel.running || kernel.restarting || kernel.stopping || !profiles.currentProfile)
      throw new Error()
    const { names, skipped, unavailable } = await SubscriptionProbeTargets(
      kernel.pid,
      profiles.currentProfile.id,
      versions.value,
    )
    if (n !== generation) return
    let success = 0,
      failure = 0
    if (names.length) {
      task = nodeLatencyScheduler.submit({
        probeContext: latencyContext(kernel),
        nodes: names,
        url: settings.app.kernel.testUrl || DefaultTestURL,
        timeout: settings.app.kernel.testTimeout || DefaultTestTimeout,
        concurrency: settings.app.kernel.concurrencyLimit || DefaultConcurrencyLimit,
      })
      const summary = await task.done
      if (n !== generation) return
      success = summary.success
      failure = summary.failure
    }
    checkMessage.value = t('batch.checkResult', [success, failure, skipped, unavailable])
  } catch {
    if (n === generation) checkMessage.value = t('batch.unavailable')
  } finally {
    if (n === generation) {
      task = undefined
      checking.value = false
    }
  }
}
</script>
<template>
  <div
    v-if="selecting || busy || report || warning"
    class="surface-inset p-12 mb-12 flex flex-col gap-8"
  >
    <div class="flex flex-wrap items-center gap-8">
      <template v-if="selecting">
        <Button size="small" :disabled="busy" @click="selectVisible">{{
          t('batch.visible')
        }}</Button>
        <Button size="small" :disabled="busy || !selected.length" @click="selected = []">{{
          t('batch.clear')
        }}</Button>
        <span class="text-12">{{
          t('batch.selection', [selected.length, available, hidden])
        }}</span>
        <Button size="small" :disabled="busy || !selected.length" @click="emit('saveWorkflow')">{{
          t('workflow.saveAs')
        }}</Button>
        <span>{{ t('batch.proxy') }}</span>
        <Select v-model="mode" :options="modes" :disabled="busy" size="small" />
        <Button
          type="primary"
          :disabled="!available || busy || checking || needsReview || !!warning"
          @click="run()"
          >{{ t('batch.update') }}</Button
        >
      </template>
      <Button v-if="report || busy || warning" type="link" @click="open = true">{{
        busy ? t('batch.stage.' + phase) + ' ' + count : t('batch.results')
      }}</Button>
    </div>
    <small v-if="selecting" class="text-secondary">{{ t('batch.hint') }}</small>
    <div v-if="selecting && !busy && invalid.length" class="text-12">
      {{
        invalid
          .map((item) => nameOf(item.id) + ' · ' + t('batch.reason.' + item.reason))
          .join(' / ')
      }}
    </div>
  </div>
  <Modal
    v-model:open="open"
    size="drawer"
    title="batch.results"
    :submit="false"
    cancel-text="common.close"
  >
    <div class="flex flex-col gap-12">
      <div v-if="busy" role="status">{{ t('batch.stage.' + phase) }} · {{ count }}</div>
      <div v-if="needsReview || warning" role="alert">
        {{ warning || t('batch.review') }}
        <Button :disabled="busy" @click="reload">{{ t('batch.reload') }}</Button>
      </div>
      <template v-if="report">
        <strong>{{
          t('batch.summary', [saved, skipped, report.items.length - saved - skipped])
        }}</strong>
        <p v-if="report.changedIds.length && saved < report.items.length">
          {{ t('batch.partial') }}
        </p>
        <div class="flex flex-wrap gap-8 items-center">
          <Button
            v-if="failed.length"
            :disabled="busy || checking || needsReview"
            @click="run(true)"
            >{{ t('batch.retry', [failed.length]) }}</Button
          >
          <template v-if="Object.keys(versions).length">
            <Button :loading="checking" @click="checkChanges">{{ t('batch.check') }}</Button>
            <small>{{ t('batch.checkHint') }}</small>
          </template>
        </div>
        <div v-if="checkMessage" role="status">{{ checkMessage }}</div>
        <section
          v-for="item in report.items"
          :key="item.id"
          class="surface-inset p-12 flex flex-col gap-6 break-all"
        >
          <div class="flex flex-wrap items-center gap-8">
            <strong>{{ nameOf(item.id) }}</strong>
            <span>{{ t('batch.state.' + item.state) }}</span>
            <Button
              v-if="store.getSubscribeById(item.id)"
              type="link"
              size="small"
              class="ml-auto"
              @click="edit(item.id)"
              >{{ t('common.edit') }}</Button
            >
          </div>
          <span v-if="item.reason">{{ t('batch.reason.' + item.reason) }}</span>
          <template v-if="item.diff">
            <span>{{
              t('subscribes.diff.counts', [
                item.diff.added.length,
                item.diff.removed.length,
                item.diff.renamed.length,
                item.diff.changed.length,
              ])
            }}</span>
            <span v-if="item.diff.alsoRenamed.length">{{
              t('batch.also', [item.diff.alsoRenamed.length])
            }}</span>
            <span v-if="item.diff.dns">{{ t('subscribes.diff.dns') }}</span>
            <span v-if="item.diff.reordered">{{ t('subscribes.diff.reordered') }}</span>
            <span class="text-secondary">{{ t('subscribes.diff.' + status(item)) }}</span>
          </template>
        </section>
      </template>
    </div>
  </Modal>
</template>
