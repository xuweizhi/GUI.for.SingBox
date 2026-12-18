import { defineStore } from 'pinia'
import { computed, ref } from 'vue'

import { ListOperations, CancelOperation, type Operation } from '@/bridge/browser/go/bridge/App'
import { onRuntimeEvent } from '@/bridge/browser/shared/webui'

export const useOperationsStore = defineStore('operations', () => {
  const items = ref<Operation[]>([])
  const active = computed(() => items.value.filter((o) => !o.finishedAt))
  const workflows = computed(() => items.value.filter((job) => job.kind === 'subscriptionWorkflow'))
  const savedWorkflows = computed(() =>
    workflows.value
      .filter((job) => job.finishedAt && job.summary?.commit === 'saved')
      .sort((a, b) => b.revision - a.revision),
  )
  const lastUpgrade = computed(
    () =>
      items.value
        .filter((o) => o.kind === 'coreUpgrade' && o.finishedAt)
        .sort((a, b) => b.revision - a.revision)[0],
  )
  const available = ref(false)
  const instance = ref('')
  let revision = -1,
    epoch = 0,
    flight = false,
    pending = false
  async function refresh() {
    if (flight) {
      pending = true
      return
    }
    flight = true
    const generation = epoch
    try {
      const result = await ListOperations()
      if (generation !== epoch || !Array.isArray(result?.items)) return
      if (instance.value === result.instance && result.revision < revision) return
      instance.value = result.instance
      revision = result.revision
      items.value = [...result.items]
      available.value = true
    } catch {
      if (generation === epoch) available.value = false
    } finally {
      if (generation === epoch) {
        flight = false
        if (pending) {
          pending = false
          void refresh()
        }
      }
    }
  }
  function listen() {
    void refresh()
    const off = onRuntimeEvent('operationChanged', () => void refresh())
    const reconnect = onRuntimeEvent('streamConnected', () => void refresh())
    window.addEventListener('focus', refresh)
    const timer = setInterval(() => {
      if (active.value.length || !available.value) void refresh()
    }, 6000)
    return () => {
      off()
      reconnect()
      clearInterval(timer)
      window.removeEventListener('focus', refresh)
      epoch++
      pending = flight = false
      items.value = []
      revision = -1
      available.value = false
      instance.value = ''
    }
  }
  async function cancel(id: string) {
    try {
      await CancelOperation(id)
    } finally {
      await refresh()
    }
  }
  return {
    items,
    active,
    lastUpgrade,
    workflows,
    savedWorkflows,
    instance,
    available,
    listen,
    refresh,
    cancel,
  }
})
