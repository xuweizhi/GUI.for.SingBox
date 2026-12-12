<script setup lang="ts">
import {
  computed,
  ref,
  shallowRef,
  onMounted,
  onUnmounted,
  onActivated,
  onDeactivated,
  watch,
} from 'vue'
import { useI18n } from 'vue-i18n'

import {
  GetStatisticsStatus,
  QueryStatistics,
  SetStatisticsOptions,
  ClearStatistics,
} from '@/bridge'
import { confirm } from '@/utils'
import { formatBytes } from '@/utils/format'

import type { StatisticsReport, StatisticsStatus, StatisticsOptions } from '@/types/statistics'

import TrafficTrend from './TrafficTrend.vue'
import { statisticsRange, ranges, type Range } from './trend'

const { t, te } = useI18n()
const range = ref<Range>('day')
const status = ref<StatisticsStatus>()
const draft = ref<StatisticsOptions>({ enabled: false, details: false, days: 7, limitMiB: 128 })
const draftVersion = ref('')
const report = shallowRef<StatisticsReport>()
const interval = ref(statisticsRange(range.value))
const loading = ref(false)
const saving = ref(false)
const error = ref(false)
let revision = 0
let timer: ReturnType<typeof setInterval> | undefined
const dirty = computed(() => JSON.stringify(draft.value) !== JSON.stringify(status.value?.options))

const conflict = computed(
  () => dirty.value && !!status.value && draftVersion.value !== status.value.version,
)

function loadOptions(source: StatisticsStatus) {
  draft.value = { ...source.options }
  draftVersion.value = source.version
}

async function refresh() {
  const version = ++revision
  const query = statisticsRange(range.value)
  loading.value = true
  try {
    const next = await GetStatisticsStatus()
    if (version !== revision) return
    if (
      !status.value ||
      !dirty.value ||
      JSON.stringify(next.options) === JSON.stringify(draft.value)
    )
      loadOptions(next)
    status.value = next
    const data = await QueryStatistics(query)
    if (version !== revision) return
    interval.value = query
    report.value = data
    error.value = false
  } catch {
    if (version === revision) error.value = true
  } finally {
    if (version === revision) loading.value = false
  }
}
function activate() {
  if (timer) return
  void refresh()
  timer = setInterval(() => {
    if (!loading.value && !saving.value) void refresh()
  }, 60000)
}
function deactivate() {
  ++revision
  clearInterval(timer)
  timer = undefined
}
onMounted(activate)
onActivated(activate)
onUnmounted(deactivate)
onDeactivated(deactivate)
watch(range, () => {
  report.value = undefined
  void refresh()
})
async function change(clear = false) {
  const current = status.value
  if (!current || saving.value || (!clear && conflict.value)) return
  const options = { ...draft.value }
  const expected = draftVersion.value
  saving.value = true
  try {
    if (
      clear ||
      options.days < current.options.days ||
      options.limitMiB < current.options.limitMiB
    ) {
      try {
        await confirm(
          t('router.statistics'),
          clear
            ? t('statistics.confirmClear', [formatBytes(current.bytes)])
            : t('statistics.confirmTrim', [options.days, options.limitMiB]),
          { type: 'text', danger: true },
        )
      } catch {
        return
      }
    }
    ++revision
    const result = clear
      ? await ClearStatistics(true, current.version)
      : await SetStatisticsOptions(options, expected)
    if (!timer) return
    status.value = result
    loadOptions(result)
    if (clear) report.value = undefined
    await refresh()
  } catch {
    if (timer) await refresh()
    error.value = !conflict.value
  } finally {
    saving.value = false
  }
}
const totals = computed(() => {
  const b = report.value?.total
  if (!b) return []
  return [
    ['upload', b.seconds ? formatBytes(b.upload) : '—'],
    ['download', b.seconds ? formatBytes(b.download) : '—'],
    ['connections', b.connectionSamples ? String(b.peakConnections) : '—'],
    ['memory', b.memorySamples ? formatBytes(b.peakMemory) : '—'],
    [
      'coverage',
      Math.floor(b.seconds / 3600) +
        'h ' +
        Math.floor((b.seconds % 3600) / 60) +
        'm ' +
        (b.seconds % 60) +
        's',
    ],
  ] as const
})
const difference = computed(() => {
  const data = report.value
  return data
    ? data.total.upload +
        data.total.download -
        Object.values(data.rules).reduce((sum, n) => sum + n, 0)
    : 0
})
const dimensions = ['rules', 'exits'] as const
const rank = (items: Record<string, number>) =>
  Object.entries(items)
    .sort((a, b) => b[1] - a[1])
    .slice(0, 10)
</script>
<template>
  <div class="flex flex-col gap-12 pb-16">
    <Card>
      <div class="flex flex-wrap items-center gap-8">
        <Button
          v-for="key in ranges"
          :key="key"
          :type="range === key ? 'primary' : 'text'"
          size="small"
          @click="range = key"
          >{{ t('statistics.' + key) }}</Button
        >
        <Button class="ml-auto" size="small" :loading="loading" @click="refresh">{{
          t('common.refresh')
        }}</Button>
      </div>
      <div v-if="error" role="alert" class="warn mt-12">{{ t('statistics.error') }}</div>
      <div v-if="status" class="text-12 mt-12" role="status">
        {{ t('statistics.state.' + status.state) }}
        <span v-if="status.last">
          · {{ t('statistics.last') }} {{ new Date(status.last * 1000).toLocaleString() }}</span
        >
        <span v-if="interval.start < Date.now() / 1000 - status.options.days * 86400 - 60">
          · {{ t('statistics.retention') }}</span
        >
      </div>
    </Card>
    <div class="metrics">
      <Card v-for="[name, value] in totals" :key="name">
        <div class="text-12 text-muted">{{ t('statistics.' + name) }}</div>
        <strong class="text-16">{{ value }}</strong>
      </Card>
    </div>
    <Card v-if="report" :title="t('statistics.trend')">
      <TrafficTrend v-if="report.total.seconds" :points="report.points" :step="interval.step" />
      <p v-else class="text-13 text-muted">{{ t('statistics.empty') }}</p>
      <p class="text-12 text-muted">{{ t('statistics.disclaimer') }}</p>
      <small v-if="report.corrupt" class="warn">{{ t('statistics.corrupt') }}</small>
    </Card>
    <Card v-if="report?.detailed" :title="t('statistics.estimate')">
      <div class="rankings">
        <div v-for="dimension in dimensions" :key="dimension">
          <div class="mb-8 text-13">{{ t('statistics.' + dimension) }}</div>
          <div
            v-for="[name, bytes] in rank(report[dimension])"
            :key="name"
            class="flex gap-8 justify-between text-12 py-4"
          >
            <span class="break-all">{{
              te('statistics.category.' + name) ? t('statistics.category.' + name) : name
            }}</span>
            <strong class="shrink-0">{{ formatBytes(bytes) }}</strong>
          </div>
        </div>
      </div>
      <p class="text-12">
        {{
          t(difference < 0 ? 'statistics.bias' : 'statistics.unattributed', [
            formatBytes(Math.abs(difference)),
          ])
        }}
      </p>
      <div class="text-muted text-12">
        {{ t('statistics.explain') }} {{ report.truncated ? t('statistics.truncated') : '' }}
      </div>
    </Card>
    <Card v-if="status" :title="t('statistics.settings')">
      <div class="settings flex items-center gap-12 flex-wrap text-13">
        <label
          ><input v-model="draft.enabled" type="checkbox" /> {{ t('statistics.enable') }}</label
        >
        <label
          ><input v-model="draft.details" type="checkbox" :disabled="!draft.enabled" />
          {{ t('statistics.details') }}</label
        >
        <label
          >{{ t('statistics.keep') }}
          <select v-model.number="draft.days">
            <option v-for="days in [1, 7, 30]" :key="days" :value="days">{{ days }}</option>
          </select></label
        >
        <label>MiB <input v-model.number="draft.limitMiB" type="number" min="1" max="128" /></label>
        <Button
          size="small"
          type="primary"
          :disabled="
            !dirty ||
            conflict ||
            saving ||
            !Number.isInteger(draft.limitMiB) ||
            draft.limitMiB < 1 ||
            draft.limitMiB > 128
          "
          @click="change()"
          >{{ t('common.save') }}</Button
        >
      </div>
      <div v-if="conflict" role="alert" class="warn text-12">
        {{ t('statistics.conflict') }}
        <Button size="small" type="text" @click="loadOptions(status)">{{
          t('statistics.reloadOptions')
        }}</Button>
      </div>
      <p class="text-muted text-12">{{ t('statistics.privacy') }}</p>
      <div class="flex items-center gap-8 flex-wrap text-12">
        {{ t('statistics.used', [formatBytes(status.bytes)]) }}
        <span v-if="status.oldest">
          · {{ t('statistics.since') }} {{ new Date(status.oldest * 1000).toLocaleString() }}</span
        >
        <Button size="small" type="text" :disabled="saving" @click="change(true)">{{
          t('statistics.clear')
        }}</Button>
      </div>
    </Card>
  </div>
</template>
<style scoped>
.metrics,
.rankings {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(min(100%, 134px), 1fr));
  gap: 12px;
}
@media (max-width: 480px) {
  .metrics > :last-child {
    grid-column: 1 / -1;
  }
}
.rankings {
  grid-template-columns: repeat(auto-fit, minmax(min(100%, 235px), 1fr));
  gap: 24px;
}
.settings input[type='number'],
.settings select {
  max-width: 68px;
  background: var(--surface-bg);
  color: inherit;
  border: 1px solid var(--surface-border);
  border-radius: 6px;
  padding: 4px;
}
.warn {
  color: var(--color-danger);
}
</style>
