<script setup lang="ts">
import { computed, ref, watch, onScopeDispose } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'

import {
  GetProbeOptions,
  GetNodeProbeResult,
  StartNodeProbe,
  type ProbeOptions,
  type ProbeKind,
  type ProbeResult,
} from '@/bridge/browser/go/bridge/App'

import { useOperationsStore } from '@/stores/operations'
import { confirm, formatBytes, sampleID } from '@/utils'

const props = defineProps<{
  names: string[]
  selected?: string
  exit?: { runtimeRevision?: string; ip?: string; checkedAt: number }
}>()
const { t } = useI18n()
const route = useRoute()
const router = useRouter()
const store = useOperationsStore()
const kinds: ProbeKind[] = ['connect', 'udp', 'download']
const proxy = ref(''),
  target = ref(''),
  jobId = ref(''),
  error = ref('')
const tests = ref<ProbeKind[]>([])
const budget = ref(5)
const options = ref<ProbeOptions>()
const result = ref<ProbeResult>()
const starting = ref(false)
const includeExit = ref(false)
watch(
  () => [props.exit, jobId.value],
  () => {
    includeExit.value = false
  },
)
const destination = computed(() => options.value?.targets.find((v) => v.id === target.value))
const job = computed(() => store.items.find((o) => o.id === jobId.value && o.kind === 'nodeProbe'))
const busy = computed(() => starting.value || (!!job.value && !job.value.finishedAt))
let rev = 0,
  reportRev = 0
onScopeDispose(() => {
  rev++
  reportRev++
})
watch(
  () => props.names,
  (names) => {
    if (!names.includes(proxy.value))
      proxy.value = names.find((n) => n === props.selected) || names[0] || ''
  },
  { immediate: true },
)
async function load() {
  const n = ++rev
  options.value = undefined
  error.value = ''
  if (!proxy.value) return
  try {
    const data = await GetProbeOptions(proxy.value)
    if (n !== rev) return
    options.value = data
    target.value = data.targets[0]?.id || ''
    tests.value = destination.value?.connect ? ['connect'] : []
  } catch {
    if (n === rev) error.value = 'unsupported'
  }
}
watch(proxy, load, { immediate: true })
watch(target, () => {
  tests.value = destination.value?.connect ? ['connect'] : []
})
// A drawer link is a navigation request, not a permanent selection lock.
watch(
  () => route?.query?.operation,
  (id) => {
    jobId.value = typeof id === 'string' ? id : ''
  },
  { immediate: true },
)
watch(
  [() => store.instance, () => store.items, () => route?.query?.operation],
  ([instance, items], [previous]) => {
    if (previous && instance !== previous) jobId.value = ''
    if (!jobId.value) jobId.value = items.find((o) => o.kind === 'nodeProbe')?.id || ''
  },
  { immediate: true },
)
watch(
  [() => job.value?.id, () => job.value?.revision],
  async (_, __, onCleanup) => {
    const n = ++reportRev
    const selected = job.value
    if (!selected) {
      result.value = undefined
      return
    }
    if (selected.resultCode) {
      error.value = selected.resultCode
      result.value = undefined
      return
    }
    try {
      const value = await GetNodeProbeResult(selected.id)
      if (n === reportRev) {
        result.value = value ?? undefined
        if (value && selected.finishedAt) {
          const timer = setTimeout(
            () => {
              result.value = undefined
              error.value = 'expired'
            },
            Math.max(0, selected.finishedAt + 300000 - Date.now()),
          )
          onCleanup(() => clearTimeout(timer))
        }
        error.value = !value && selected.finishedAt ? 'expired' : ''
      }
    } catch {
      if (n === reportRev) {
        error.value = 'stale'
        result.value = undefined
      }
    }
  },
  { immediate: true },
)
async function start() {
  if (busy.value || !options.value?.runtimeRevision || !destination.value || !tests.value.length)
    return
  const request = {
    requestId: sampleID(),
    proxy: proxy.value,
    targetSetId: target.value,
    runtimeRevision: options.value.runtimeRevision,
    tests: [...tests.value],
    maxBytes: budget.value * 1048576,
  }
  try {
    await confirm(
      'service.nodeProbe',
      t('probe.confirm', [
        proxy.value,
        destination.value.label,
        request.tests.includes('download') ? budget.value : 0,
      ]),
    )
  } catch {
    return
  }
  if (busy.value || request.runtimeRevision !== options.value?.runtimeRevision) return
  starting.value = true
  error.value = ''
  result.value = undefined
  try {
    const id = await StartNodeProbe(request)
    jobId.value = id
    if (route?.query?.operation) {
      void router.replace({ query: { ...route.query, operation: id } }).catch(() => {})
    }
    await store.refresh()
  } catch {
    error.value = 'unsupported'
  } finally {
    starting.value = false
  }
}
</script>
<template>
  <details class="surface-inset p-12" :open="!!route?.query?.operation">
    <summary class="cursor-pointer">{{ t('probe.title') }}</summary>
    <div class="flex flex-col gap-8 mt-8">
      <div class="flex flex-wrap gap-8">
        <Select
          v-model="proxy"
          :disabled="busy"
          :options="names.map((value) => ({ value, label: value }))"
        /><Button size="small" :disabled="busy" @click="load">{{ t('service.refresh') }}</Button>
      </div>
      <span v-if="!options?.targets.length">{{ t('probe.disabled') }}</span>
      <span v-else-if="!options.runtimeRevision">{{ t('probe.unsupported') }}</span>
      <template v-else>
        <span>{{ options.chain?.join(' → ') }}</span>
        <Select
          v-model="target"
          :disabled="busy"
          :options="options.targets.map((v) => ({ value: v.id, label: v.label }))"
        />
        <template v-for="k in kinds" :key="k">
          <label v-if="destination?.[k]" class="break-all"
            ><input v-model="tests" type="checkbox" :disabled="busy" :value="k" />
            {{ t('service.' + k) }} · {{ destination[k] }}</label
          >
        </template>
        <label v-if="tests.includes('download')"
          >{{ t('probe.budget') }}
          <select v-model="budget" :disabled="busy">
            <option v-for="n in [1, 5, 10, 20]" :key="n" :value="n">{{ n }} MiB</option>
          </select></label
        >
        <small>{{ t('probe.notice') }}</small>
        <Button type="primary" :disabled="busy || !tests.length" @click="start">{{
          t('probe.start')
        }}</Button>
      </template>
      <div v-if="job" role="status">
        {{ t('service.' + job.state) }} · {{ t('service.' + job.phase) }}
        <Button v-if="job.cancellable" @click="store.cancel(job.id)">{{
          t('common.cancel')
        }}</Button>
      </div>
      <p v-if="error" role="alert">{{ t('probe.' + error) }}</p>
      <template v-if="result">
        <label v-if="exit?.ip && exit.runtimeRevision === result.runtimeRevision"
          ><input v-model="includeExit" type="checkbox" /> {{ t('probe.includeExit') }}
          <span v-if="includeExit"
            >{{ exit.ip }} · {{ new Date(exit.checkedAt).toLocaleString() }}</span
          ></label
        >
        <strong>{{ result.chain.join(' → ') }} · {{ result.target }}</strong>
        <small>{{ new Date(result.checkedAt).toLocaleString() }}</small>
        <div v-for="m in result.metrics" :key="m.kind">
          {{ t('service.' + m.kind) }} · {{ t('probe.' + m.state) }} · {{ m.elapsedMs }} ms
          <template v-if="m.kind === 'udp'">
            · {{ m.replies || 0 }} / {{ m.attempts || 0 }}</template
          >
          <template v-if="m.kind === 'download'">
            · {{ formatBytes(m.bytes || 0) }} · {{ t('probe.first') }} {{ m.firstByteMs || 0 }} ms
            <strong v-if="m.bytesPerSecond">{{ formatBytes(m.bytesPerSecond) }}/s</strong></template
          >
          <span v-if="m.reason"> · {{ t('probe.' + m.reason) }}</span>
        </div>
      </template>
    </div>
  </details>
</template>
<style scoped>
input {
  appearance: auto;
  accent-color: var(--primary-color);
}
select {
  color: inherit;
  background: var(--bg-color);
  padding: 4px;
}
</style>
