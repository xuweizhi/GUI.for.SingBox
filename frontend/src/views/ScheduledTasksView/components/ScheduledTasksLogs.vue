<script setup lang="ts">
import { ref, computed } from 'vue'
import { useI18n } from 'vue-i18n'

import { useLogsStore, useScheduledTasksStore } from '@/stores'
import { buildSmartRegExp, confirm, formatDate, message } from '@/utils'

import SubscriptionResult from '@/components/_common/SubscriptionResult.vue'

import type { Column } from '@/components/Table/index.vue'

interface Props {
  id?: string
  operationId?: string
}

const props = withDefaults(defineProps<Props>(), { id: '', operationId: '' })

const { t } = useI18n()
const logsStore = useLogsStore()
const scheduledTasksStore = useScheduledTasksStore()

const selectedTaskId = ref(props.id || '')
const keywords = ref('')
const operation = ref(props.operationId || '')

const columns: Column[] = [
  {
    title: 'scheduledtask.name',
    align: 'center',
    key: 'name',
  },
  {
    title: 'scheduledtasks.startTime',
    align: 'center',
    key: 'startTime',
    sort: (a, b) => a.startTime - b.startTime,
    customRender: ({ value }) => formatDate(value, 'YYYY-MM-DD HH:mm:ss'),
  },
  {
    title: 'scheduledtasks.endTime',
    align: 'center',
    key: 'endTime',
    customRender: ({ value }) => formatDate(value, 'YYYY-MM-DD HH:mm:ss'),
  },
  {
    title: 'scheduledtasks.duration',
    align: 'center',
    key: 'duration',
    sort: (a, b) => a.endTime - a.startTime - (b.endTime - b.startTime),
    customRender: ({ record }) => {
      return ((record.endTime - record.startTime) / 1000).toFixed(2) + 's'
    },
  },
  {
    title: 'scheduledtasks.result',
    align: 'center',
    key: 'result',
  },
]

const taskOptions = computed(() =>
  [{ label: 'workspace.all', value: '' }].concat(
    scheduledTasksStore.scheduledtasks.map((v) => ({
      label: v.name,
      value: v.id,
    })),
  ),
)

const filteredLogs = computed(() => {
  const q = keywords.value.trim()
  const matcher = q ? buildSmartRegExp(q, 'i') : null
  const selectedTask = selectedTaskId.value
    ? scheduledTasksStore.getScheduledTaskById(selectedTaskId.value)
    : undefined
  return logsStore.scheduledtasksLogs
    .filter((v) => {
      if (operation.value && v.operationId !== operation.value) return false
      const hitTask = selectedTaskId.value
        ? v.id
          ? v.id === selectedTaskId.value
          : Boolean(selectedTask && v.name === selectedTask.name)
        : true
      if (!hitTask) return false
      if (!matcher) return true
      const text = Array.isArray(v.result)
        ? v.result.map((entry: any) => String(entry?.result ?? entry ?? '')).join(' ')
        : String(v.result ?? '')
      return matcher.test(v.name) || matcher.test(text)
    })
    .map((v, idx) => ({
      ...v,
      _rowKey: v.operationId || `${v.id || v.name}-${v.startTime}-${v.endTime}-${idx}`,
    }))
})

const clearLogs = async () => {
  if (logsStore.scheduledtasksLogs.length === 0) return
  const ok = await confirm(
    t('common.clear'),
    t('common.confirmClear', [t('scheduledtasks.logs')]),
    { type: 'text', danger: true, okText: 'common.clear' },
  ).then(
    () => true,
    () => false,
  )
  if (ok) await scheduledTasksStore.clearScheduledTaskLogs().catch(message.error)
}
</script>

<template>
  <div class="h-full flex flex-col">
    <div class="flex flex-wrap items-center gap-8">
      <Button v-if="operation" size="small" @click="operation = ''"
        >{{ operation.slice(0, 8) }} ×</Button
      >
      <span class="text-12 text-muted"> {{ t('scheduledtask.name') }}: </span>
      <Select v-model="selectedTaskId" :options="taskOptions" size="small" />
      <Input
        v-model="keywords"
        clearable
        size="small"
        :placeholder="t('common.keywords')"
        class="flex-1 min-w-160"
      />
      <Button
        v-tips="'common.clear'"
        :aria-label="t('common.clear')"
        :disabled="logsStore.scheduledtasksLogs.length === 0"
        icon="clear"
        size="small"
        type="text"
        @click="clearLogs"
      />
    </div>

    <div
      v-if="filteredLogs.length === 0"
      class="flex-1 flex flex-col items-center justify-center gap-8"
    >
      <span v-if="operation">{{ t('subscribes.apply.waitHistory') }}</span>
      <Empty v-else />
      <Button
        v-if="keywords.trim() || selectedTaskId"
        size="small"
        @click="
          () => {
            keywords = ''
            selectedTaskId = ''
          }
        "
      >
        {{ t('workspace.clearFilters') }}
      </Button>
    </div>

    <Table
      v-else
      :columns="columns"
      :data-source="filteredLogs"
      row-key="_rowKey"
      sort="startTime"
      class="mt-8"
    >
      <template #result="{ record }">
        <div v-if="record.summary" class="text-left mb-6">
          <span
            >{{ t('service.' + record.summary.state) }} ·
            {{ record.summary.batchId.slice(0, 8) }}</span
          >
          <SubscriptionResult :summary="record.summary" />
          <RouterLink v-if="record.application?.failed" to="/netcheck">{{
            t('service.details')
          }}</RouterLink>
        </div>
        <div v-else-if="record.application" class="text-left text-12 mb-6">
          {{ t('subscribes.apply.' + record.application.state) }} ·
          {{ record.application.batch.slice(0, 8) }}
          <div v-if="record.application.reason">
            {{ t('subscribes.apply.' + record.application.reason) }}
          </div>
          <div v-if="record.application.tested || record.application.skipped">
            {{
              t('subscribes.apply.checks', [
                record.application.tested || 0,
                record.application.failed || 0,
                record.application.skipped || 0,
              ])
            }}
            <span v-for="(count, kind) in record.application.errors" :key="String(kind)">
              · {{ kind }} {{ count }}</span
            >
            <RouterLink v-if="record.application.failed" to="/netcheck">{{
              t('router.netcheck')
            }}</RouterLink>
          </div>
        </div>
        <div class="flex flex-col gap-6 text-left">
          <div
            v-for="(item, index) in record.result"
            :key="`${record._rowKey}-${index}`"
            class="break-all"
          >
            <span
              v-if="item.skipped || item.uncommitted || item.action === 'batch'"
              class="text-muted"
              >●</span
            >
            <span
              v-else
              :style="{ color: item.ok ? 'var(--success-color)' : 'var(--danger-color)' }"
              >●</span
            >
            <template v-if="!record.summary">{{ item.result }}</template>
            <template v-else-if="item.action === 'sync'">{{
              t(item.ok ? 'subscribes.apply.syncComplete' : 'subscribes.apply.syncFailed')
            }}</template>
            <template v-else-if="item.action === 'batch'">{{ t('workflow.uncommitted') }}</template>
            <template v-else>
              {{ t('subscribes.apply.itemIndex', [Number(index) + 1]) }} ·
              {{
                t(
                  'workflow.' +
                    (item.skipped
                      ? 'skipped'
                      : item.uncommitted
                        ? 'uncommitted'
                        : item.ok
                          ? 'saved'
                          : 'failed'),
                )
              }}
            </template>
            <span v-if="item.changes">
              ·
              {{
                t('subscribes.diff.counts', [
                  item.changes.added,
                  item.changes.removed,
                  item.changes.renamed,
                  item.changes.changed,
                ])
              }}</span
            >
          </div>
        </div>
      </template>
    </Table>
  </div>
</template>
