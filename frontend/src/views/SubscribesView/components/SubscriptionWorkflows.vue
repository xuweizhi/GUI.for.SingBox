<script setup lang="ts">
import { computed, ref, watch, onScopeDispose } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'

import {
  ListSubscriptionWorkflows,
  SaveSubscriptionWorkflow,
  DeleteSubscriptionWorkflow,
  PreviewSubscriptionWorkflow,
  StartSubscriptionWorkflow,
  GetSubscriptionWorkflowResult,
  type WorkflowList,
  type SubscriptionWorkflow,
  type WorkflowPreview,
  type WorkflowResult,
  type WorkflowMode,
  type WorkflowAction,
} from '@/bridge/app'
import { SubscriptionProbeTargets } from '@/bridge/browser/go/bridge/App'

import { DefaultConcurrencyLimit, DefaultTestTimeout, DefaultTestURL } from '@/constant/app'
import {
  useAppSettingsStore,
  useKernelApiStore,
  useProfilesStore,
  useSubscribesStore,
  useWebuiAuthStore,
} from '@/stores'
import { useOperationsStore } from '@/stores/operations'
import { confirm, sampleID } from '@/utils'
import {
  skipReason,
  workflowEligible,
  webWorkflowResult,
  workflowStatus,
  type BatchReport,
} from '@/utils/subscriptionBatch'
import { latencyContext } from '@/views/HomeView/nodeHealth'
import { nodeLatencyScheduler, type LatencyTaskHandle } from '@/views/HomeView/nodeLatencyScheduler'

import SubscriptionResult from '@/components/_common/SubscriptionResult.vue'

const props = defineProps<{ selected: string[] }>()
const { t } = useI18n()
const route = useRoute()
const router = useRouter()
const subs = useSubscribesStore()
const profiles = useProfilesStore()
const kernel = useKernelApiStore()
const settings = useAppSettingsStore()
const auth = useWebuiAuthStore()
const ops = useOperationsStore()
const visible = ref(false)
const busy = ref(false)
const view = ref<'list' | 'edit' | 'preview' | 'server' | 'web'>('list')
const list = ref<WorkflowList>({ version: 1, revision: '', items: [] })
const draft = ref<SubscriptionWorkflow>()
const preview = ref<WorkflowPreview>()
const included = ref<string[]>([])
const id = ref('')
const operation = ref('')
const detail = ref<WorkflowResult>()
const web = ref<BatchReport>()
const status = ref('')
const warning = ref('')
const requestID = ref('')
const modes: WorkflowMode[] = ['inherit', 'none', 'system', 'custom', 'kernel']
const actions: WorkflowAction[] = ['save', 'apply', 'apply-test']
const current = computed(() => list.value.items.find((item) => item.id === id.value))
const sources = computed(() => subs.subscribes)
const label = (key: string) => subs.getSubscribeById(key)?.name || key
const job = computed(() => ops.workflows.find((item) => item.id === operation.value))
const kernelProxyReady = computed(() => kernel.running && !!kernel.getProxyEndpoint())
const allowed = computed(() =>
  preview.value ? workflowEligible(preview.value, sources.value, kernelProxyReady.value) : [],
)
const subset = computed(() => included.value.filter((key) => allowed.value.includes(key)))
const exact = computed(
  () =>
    !!preview.value?.token &&
    preview.value.items.length === included.value.length &&
    preview.value.items.every(
      (row) => included.value.includes(row.id) && allowed.value.includes(row.id),
    ),
)
const webOutcome = computed(() =>
  web.value && preview.value ? webWorkflowResult(preview.value, web.value) : undefined,
)
const retry = computed(() =>
  view.value === 'web'
    ? webOutcome.value?.retry || []
    : detail.value?.items.filter((row) => row.retryable).map((row) => row.id) || [],
)
const eligibleRetry = computed(
  () =>
    (view.value === 'server' || view.value === 'web') &&
    !!current.value &&
    retry.value.length > 0 &&
    retry.value.every((key) => current.value!.subscriptionIds.includes(key)),
)
const missing = computed(
  () => draft.value?.subscriptionIds.filter((key) => !subs.getSubscribeById(key)) || [],
)
let generation = 0
let detailRevision = 0
let probes: LatencyTaskHandle | undefined

function errorText(error: unknown) {
  const code = error instanceof Error ? error.message : String(error)
  return t(
    'workflow.' +
      ([
        'workflowInvalid',
        'workflowUnsupported',
        'workflowConflict',
        'workflowDuplicate',
        'workflowExpired',
        'workflowSaveFailed',
        'workflowResultExpired',
        'busy',
      ].includes(code)
        ? code
        : 'unknown'),
  )
}
async function perform(work: () => Promise<void>) {
  if (busy.value) return
  busy.value = true
  warning.value = ''
  const n = generation
  try {
    await work()
  } catch (error) {
    if (generation === n) warning.value = errorText(error)
  } finally {
    if (generation === n) busy.value = false
  }
}
async function load() {
  const n = generation
  const next = await ListSubscriptionWorkflows()
  if (n === generation) list.value = next
}
function edit(item?: SubscriptionWorkflow) {
  warning.value = ''
  draft.value = item
    ? { ...item, subscriptionIds: [...item.subscriptionIds] }
    : {
        id: '',
        name: '',
        subscriptionIds: [...new Set(props.selected)],
        requestMode: 'inherit',
        afterUpdate: 'save',
      }
  view.value = 'edit'
}
function show(create = false) {
  visible.value = true
  if (busy.value) return
  view.value = 'list'
  id.value = operation.value = ''
  detail.value = undefined
  void perform(async () => {
    await load()
    if (create) edit()
    await ops.refresh()
  })
}
defineExpose({ show })

function save() {
  const next = draft.value
  const n = generation
  if (!next?.subscriptionIds.length || !next.name.trim()) return
  void perform(async () => {
    const savedList = await SaveSubscriptionWorkflow(
      { ...next, name: next.name.trim() },
      list.value.revision,
    )
    if (n !== generation) return
    list.value = savedList
    const saved = list.value.items.find((row) => row.name === next.name.trim())
    if (saved) await inspect(saved.id)
    else view.value = 'list'
  })
}
async function remove(item: SubscriptionWorkflow) {
  try {
    await confirm(t('common.delete'), t('common.confirmDelete', [item.name]), {
      type: 'text',
      danger: true,
    })
  } catch {
    return
  }
  void perform(async () => {
    const n = generation
    const updated = await DeleteSubscriptionWorkflow(item.id, list.value.revision)
    if (n === generation) list.value = updated
  })
}
async function inspect(key: string, subset?: string[]) {
  if (subset && !subset.length) return
  const n = generation
  const next = await PreviewSubscriptionWorkflow(key, list.value.revision, subset)
  if (n !== generation) return
  id.value = key
  preview.value = next
  included.value = [...allowed.value]
  detail.value = undefined
  web.value = undefined
  requestID.value = sampleID() + '-' + Date.now()
  status.value = ''
  view.value = 'preview'
}
async function readDetail(key: string) {
  const revision = ++detailRevision
  const n = generation
  const currentDetail = () =>
    revision === detailRevision &&
    generation === n &&
    operation.value === key &&
    view.value === 'server'
  let received: WorkflowResult
  try {
    received = await GetSubscriptionWorkflowResult(key)
  } catch (error) {
    if (currentDetail()) throw error
    return
  }
  if (!currentDetail()) return
  warning.value = ''
  detail.value = received
  id.value = received.workflowId
}
function follow(key: string) {
  visible.value = true
  view.value = 'server'
  operation.value = key
  id.value = ''
  detail.value = undefined
  warning.value = ''
  void perform(async () => {
    await Promise.all([load(), ops.refresh()])
    await readDetail(key)
  })
}
watch(
  () => job.value?.finishedAt,
  (when) => {
    if (!when || view.value !== 'server') return
    const key = operation.value
    void readDetail(key).catch((error) => {
      if (operation.value === key) warning.value = errorText(error)
    })
  },
)
watch(
  () => route.query.operation,
  (value) => {
    if (typeof value === 'string' && value) follow(value)
  },
  { immediate: true },
)
watch(visible, (value) => {
  if (!value && route.query.operation) {
    const query = { ...route.query }
    delete query.operation
    void router.replace({ query })
  }
})
watch(
  () => auth.sessionRevision,
  () => {
    generation++
    operation.value = ''
    id.value = ''
    visible.value = false
    list.value = { version: 1, revision: '', items: [] }
    draft.value = preview.value = detail.value = web.value = undefined
    busy.value = false
    probes?.cancel()
  },
)
watch(
  () => [kernel.pid, profiles.currentProfile?.id],
  () => probes?.cancel(),
)
onScopeDispose(() => {
  generation++
  probes?.cancel()
})

function reviewAtHome() {
  visible.value = false
  void router.push('/')
}
function run() {
  const planned = preview.value
  if (!planned?.token || !exact.value || planned.executor === 'blocked') return
  const n = generation
  const valid = () => n === generation
  void perform(async () => {
    if (planned.executor === 'server') {
      const key = await StartSubscriptionWorkflow(planned.token!, requestID.value)
      if (!valid()) return
      operation.value = key
      view.value = 'server'
      await ops.refresh()
      await readDetail(key)
      return
    }
    const initial = kernel.running && !kernel.needRestart ? kernel.pid : 0
    view.value = 'web'
    const report = await subs.updateSelected(
      planned.items.map((row) => row.id),
      undefined,
      (phase, done, total) => {
        status.value = t('batch.stage.' + phase) + ' · ' + done + ' / ' + total
      },
      valid,
      planned,
    )
    if (!valid()) return
    web.value = report
    const result = webWorkflowResult(planned, report)
    status.value = t(workflowStatus(planned, report))
    if (!result.apply || !initial || !valid()) return
    const applied = await kernel.applyWorkflowChanges(initial, report.changedIds)
    if (!applied || !valid()) return
    if (applied === 'unchanged') {
      status.value = t('subscribes.apply.unchanged')
      return
    }
    status.value = t('subscribes.apply.applied')
    const versions = Object.fromEntries(
      report.items.flatMap((row) =>
        row.diff &&
        result.tests.includes(row.id) &&
        (row.diff.changed.length || row.diff.added.length)
          ? [[row.id, row.diff.version]]
          : [],
      ),
    )
    if (Object.keys(versions).length && profiles.currentProfile) {
      const pid = kernel.pid
      const { names, skipped, unavailable } = await SubscriptionProbeTargets(
        pid,
        profiles.currentProfile.id,
        versions,
      )
      if (!valid() || pid !== kernel.pid) return
      let success = 0,
        failure = 0
      if (names.length) {
        probes = nodeLatencyScheduler.submit({
          probeContext: latencyContext(kernel),
          nodes: names,
          url: settings.app.kernel.testUrl || DefaultTestURL,
          timeout: settings.app.kernel.testTimeout || DefaultTestTimeout,
          concurrency: settings.app.kernel.concurrencyLimit || DefaultConcurrencyLimit,
        })
        const summary = await probes.done
        if (!valid() || pid !== kernel.pid) return
        success = summary.success
        failure = summary.failure
      }
      status.value += ' · ' + t('batch.checkResult', [success, failure, skipped, unavailable])
    }
  })
}
</script>

<template>
  <Modal
    v-model:open="visible"
    title="workflow.title"
    size="drawer"
    :submit="false"
    cancel-text="common.close"
    :before-close="() => !busy || view !== 'web'"
  >
    <section class="workflows" data-testid="workflow-panel">
      <header>
        <Button v-if="view !== 'list'" :disabled="busy" type="link" @click="show()">{{
          t('workflow.all')
        }}</Button>
        <strong v-if="current && view !== 'list' && view !== 'edit'">{{ current.name }}</strong>
        <Button v-if="view === 'list'" :disabled="busy" type="primary" icon="add" @click="edit()">{{
          t('workflow.create')
        }}</Button>
      </header>
      <div v-if="warning" role="alert" class="text-danger">
        {{ warning }}
        <Button :disabled="busy" type="link" @click="show()">{{ t('service.refresh') }}</Button>
      </div>
      <template v-if="view === 'list'">
        <p class="text-secondary">{{ t('workflow.intro') }}</p>
        <article v-for="item in list.items" :key="item.id">
          <strong>{{ item.name }}</strong>
          <small
            >{{ t('workflow.count', [item.subscriptionIds.length]) }} ·
            {{ t('workflow.' + item.requestMode) }} · {{ t('workflow.' + item.afterUpdate) }}</small
          >
          <header>
            <Button size="small" :disabled="busy" @click="perform(() => inspect(item.id))">{{
              t('workflow.preview')
            }}</Button>
            <Button type="link" :disabled="busy" @click="edit(item)">{{ t('common.edit') }}</Button>
            <Button type="text" :disabled="busy" @click="remove(item)">{{
              t('common.delete')
            }}</Button>
          </header>
        </article>
        <template v-if="ops.workflows.length">
          <strong>{{ t('service.recent') }}</strong>
          <Button
            v-for="row in ops.workflows.slice(0, 8)"
            :key="row.id"
            type="link"
            @click="follow(row.id)"
          >
            {{ new Date(row.startedAt).toLocaleString() }} · {{ t('service.' + row.state) }} ·
            {{ row.completed || 0 }} / {{ row.total || 0 }}
          </Button>
        </template>
      </template>
      <template v-if="view === 'edit' && draft">
        <label
          >{{ t('workflow.name')
          }}<input v-model="draft.name" type="text" maxlength="64" data-testid="workflow-name"
        /></label>
        <label
          >{{ t('batch.proxy')
          }}<select v-model="draft.requestMode">
            <option v-for="mode in modes" :key="mode" :value="mode">
              {{ t('workflow.' + mode) }}
            </option>
          </select></label
        >
        <label
          >{{ t('workflow.after')
          }}<select v-model="draft.afterUpdate">
            <option v-for="action in actions" :key="action" :value="action">
              {{ t('workflow.' + action) }}
            </option>
          </select></label
        >
        <small>{{ t('workflow.policy') }}</small>
        <fieldset>
          <legend>{{ t('workflow.count', [draft.subscriptionIds.length]) }}</legend>
          <label v-for="sub in sources" :key="sub.id" class="source">
            <input
              v-model="draft.subscriptionIds"
              type="checkbox"
              :value="sub.id"
              :disabled="!!skipReason(sub) && !draft.subscriptionIds.includes(sub.id)"
            />
            {{ sub.name }}
            <small v-if="skipReason(sub)">{{ t('workflow.' + skipReason(sub)) }}</small>
          </label>
          <label v-for="key in missing" :key="key" class="source text-danger"
            ><input v-model="draft.subscriptionIds" type="checkbox" :value="key" />{{ key }} ·
            {{ t('workflow.missing') }}</label
          >
        </fieldset>
        <Button
          type="primary"
          :disabled="busy || !draft.name.trim() || !draft.subscriptionIds.length"
          @click="save"
          >{{ t('workflow.savePreview') }}</Button
        >
      </template>
      <template v-if="view === 'preview' && preview">
        <p>
          {{ t('workflow.execution') }} · <strong>{{ t('workflow.' + preview.executor) }}</strong>
        </p>
        <p>{{ t('workflow.after') }} · {{ t('workflow.application_' + preview.application) }}</p>
        <p v-if="preview.executor === 'web'" class="text-secondary">{{ t('workflow.keepOpen') }}</p>
        <p v-else-if="preview.executor === 'server'" class="text-secondary">
          {{ t('workflow.leave') }}
        </p>
        <article v-for="row in preview.items" :key="row.id">
          <label class="source">
            <input
              v-model="included"
              type="checkbox"
              :value="row.id"
              :disabled="!allowed.includes(row.id)"
            />
            <strong>{{ label(row.id) }}</strong>
          </label>
          <small
            >{{
              row.customProxySource
                ? t('workflow.proxySource.' + row.customProxySource)
                : row.requestMode
                  ? t('workflow.' + row.requestMode)
                  : '—'
            }}
            · {{ t('workflow.' + row.afterUpdate) }} · {{ t('workflow.' + row.executor) }}</small
          >
          <small v-if="row.requestMode === 'kernel' && !kernelProxyReady" class="text-danger">{{
            t('netCheck.summary.proxyMissing')
          }}</small>
          <small v-else-if="row.reason">{{ t('workflow.' + row.reason) }}</small>
          <small v-if="row.pending">{{ t('workflow.pending') }}</small>
          <small v-if="row.script">{{ t('workflow.script') }}</small>
        </article>
        <Button
          v-if="!exact"
          :disabled="busy || !subset.length"
          @click="perform(() => inspect(id, subset))"
          >{{ t('workflow.subset', [subset.length]) }}</Button
        >
        <Button v-else type="primary" :disabled="busy" @click="run">{{
          t('workflow.start')
        }}</Button>
      </template>
      <template v-else-if="view === 'server'">
        <p v-if="job" role="status">
          {{ t('service.' + job.state) }} · {{ t('service.' + job.phase) }} ·
          {{ job.completed || 0 }} / {{ job.total || 0 }}
        </p>
        <SubscriptionResult v-if="job?.summary" :summary="job.summary" />
        <small v-else-if="job?.resultCode">{{
          t(
            job.resultCode === 'busy'
              ? 'workflow.busy'
              : job.resultCode === 'cancelled'
                ? 'service.cancelled'
                : 'workflow.unknown',
          )
        }}</small>
        <Button
          v-if="job?.cancellable"
          :disabled="busy || job.state === 'cancelling'"
          @click="perform(() => ops.cancel(operation))"
          >{{ t('common.cancel') }}</Button
        >
        <article v-for="row in detail?.items" :key="row.id">
          <strong>{{ label(row.id) }} · {{ t('workflow.' + row.state) }}</strong>
          <small v-if="row.changes">{{
            t('workflow.diff', [
              row.changes.added,
              row.changes.changed,
              row.changes.removed,
              row.changes.renamed,
            ])
          }}</small>
        </article>
      </template>
      <template v-else-if="view === 'web'">
        <p role="status">{{ status }}</p>
        <p v-if="busy">{{ t('workflow.keepOpen') }}</p>
        <article v-for="row in web?.items" :key="row.id">
          {{ label(row.id) }} ·
          {{ t('workflow.' + (row.state === 'updated' ? 'saved' : row.state)) }}
          <small v-if="row.reason">{{ t('batch.reason.' + row.reason) }}</small>
        </article>
      </template>
      <Button v-if="eligibleRetry" :disabled="busy" @click="perform(() => inspect(id, retry))">{{
        t('workflow.retry', [retry.length])
      }}</Button>
      <Button
        v-if="(view === 'server' || view === 'web') && kernel.needRestart"
        :disabled="busy"
        @click="reviewAtHome"
        >{{ t('workflow.review') }}</Button
      >
    </section>
  </Modal>
</template>

<style scoped lang="less">
.workflows {
  display: flex;
  flex-direction: column;
  gap: 12px;
  overflow-wrap: anywhere;
  header,
  .source {
    display: flex;
    flex-flow: row wrap;
    gap: 8px;
    align-items: center;
  }
  article,
  fieldset,
  label {
    display: flex;
    flex-direction: column;
    gap: 6px;
    min-width: 0;
  }
  article,
  fieldset {
    border: 1px solid var(--surface-border);
    border-radius: 10px;
    padding: 12px;
  }
  p {
    margin: 0;
  }
  small {
    color: var(--muted-color);
    line-height: 1.5;
  }
  input[type='text'],
  select {
    box-sizing: border-box;
    background: transparent;
    color: inherit;
    border: 1px solid var(--surface-border);
    border-radius: 6px;
    padding: 9px;
    min-width: 0;
    width: 100%;
  }
  option {
    background: Canvas;
    color: CanvasText;
  }
  .source {
    padding-block: 3px;
    cursor: pointer;
  }
}
</style>
