import { defineStore } from 'pinia'
import { computed, ref, toRaw } from 'vue'

import type { CoreApiLogsData } from '@/types/kernel'

interface TaskLogRecord<T = any> {
  operationId?: string
  summary?: import('@/bridge/app').SubscriptionOutcome
  application?: import('@/bridge/app').SubscriptionApplication
  id?: string
  name: string
  startTime: number
  endTime: number
  result: T
}

const inferKernelLogType = (line: string): CoreApiLogsData['type'] => {
  const type = line.match(/\b(trace|debug|info|warn|warning|error|fatal|panic)\b/i)?.[1]
  if (!type) return 'info'
  return type.toLowerCase() === 'warning' ? 'warn' : (type.toLowerCase() as CoreApiLogsData['type'])
}

export const parseKernelLogLine = (line: string): CoreApiLogsData => ({
  type: inferKernelLogType(line),
  payload: line,
})

const formatKernelApiLog = ({ type, payload }: CoreApiLogsData) => `[${type}] ${payload}`

export const useLogsStore = defineStore('logs', () => {
  const kernelLogs = ref<string[]>([])
  const kernelApiLogs = ref<CoreApiLogsData[]>([])
  const scheduledtasksLogs = ref<TaskLogRecord[]>([])

  const apiEntries = ref<CoreApiLogsData[]>([])
  const processEntries = ref<CoreApiLogsData[]>([])
  const limit = 2000
  let skipHydration = false
  // Keep the newest-first API. Move array items outside the reactive proxy
  // and publish a single bounded replacement for each collection.
  const prepend = <T>(entries: T[], entry: T): T[] => {
    const next = toRaw(entries).slice(0, limit - 1)
    next.unshift(entry)
    return next
  }
  const recordKernelLog = (msg: string) => {
    const line = parseKernelLogLine(msg)
    processEntries.value = prepend(processEntries.value, {
      ...line,
      time: new Date().toISOString(),
    })
    kernelLogs.value = prepend(kernelLogs.value, msg)
    kernelApiLogs.value = prepend(kernelApiLogs.value, line)
  }

  const recordKernelApiLog = (log: CoreApiLogsData) => {
    apiEntries.value = prepend(apiEntries.value, {
      ...log,
      time: log.time || new Date().toISOString(),
    })
    kernelLogs.value = prepend(kernelLogs.value, formatKernelApiLog(log))
    kernelApiLogs.value = prepend(kernelApiLogs.value, log)
  }

  const hydrateKernelLogs = (content: string, reload = false) => {
    if (reload) skipHydration = false
    if (skipHydration) return
    const nextKernelLogs = content
      .split('\n')
      .map((line) => line.replace(/\r$/, ''))
      .filter(Boolean)
      .slice(-limit)
      .reverse()

    kernelLogs.value = nextKernelLogs
    kernelApiLogs.value = nextKernelLogs.map(parseKernelLogLine)
    processEntries.value = kernelApiLogs.value.slice()
  }

  const taskLimit = 200
  const recordScheduledTasksLog = (log: TaskLogRecord) => {
    scheduledtasksLogs.value = [log, ...toRaw(scheduledtasksLogs.value).slice(0, taskLimit - 1)]
  }

  const hydrateScheduledTasksLogs = (logs: TaskLogRecord[]) => {
    scheduledtasksLogs.value = logs.slice(0, taskLimit)
  }

  const isTasksLogEmpty = computed(() => scheduledtasksLogs.value.length === 0)

  const isEmpty = computed(() => kernelLogs.value.length === 0)

  const clearSource = (source: 'api' | 'core') => {
    if (source === 'api') apiEntries.value = []
    else {
      processEntries.value = []
      skipHydration = true
    }
  }
  const clearKernelLog = (userCleared = false) => {
    apiEntries.value = []
    processEntries.value = []
    skipHydration = userCleared

    kernelLogs.value.splice(0)
    kernelApiLogs.value.splice(0)
  }

  return {
    clearSource,
    apiEntries,
    processEntries,
    recordKernelLog,
    recordKernelApiLog,
    hydrateKernelLogs,
    clearKernelLog,
    kernelLogs,
    kernelApiLogs,
    isEmpty,
    scheduledtasksLogs,
    isTasksLogEmpty,
    recordScheduledTasksLog,
    hydrateScheduledTasksLogs,
  }
})
