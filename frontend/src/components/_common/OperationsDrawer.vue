<script setup lang="ts">
import { onMounted, onUnmounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRouter } from 'vue-router'

import { useKernelApiStore } from '@/stores'
import { useOperationsStore } from '@/stores/operations'
const { t } = useI18n()
const router = useRouter()
const store = useOperationsStore()
const kernel = useKernelApiStore()
watch(
  () => store.lastUpgrade?.id,
  (id) => {
    if (id) void kernel.syncManagedCore().catch(() => {})
  },
)
const open = ref(false)
let stop: (() => void) | undefined
onMounted(() => {
  stop = store.listen()
})
onUnmounted(() => stop?.())
function show() {
  open.value = true
  void store.refresh()
}
function details(id: string, kind: string) {
  open.value = false
  void router.push(
    kind === 'nodeProbe'
      ? { path: '/netcheck', query: { operation: id } }
      : kind === 'coreUpgrade'
        ? '/settings?tab=kernel'
        : '/scheduledtasks',
  )
}
</script>
<template>
  <button
    v-if="store.available"
    type="button"
    class="jobs"
    :title="t('service.jobs')"
    :aria-label="t('service.jobs') + ' ' + store.active.length"
    @click="show"
  >
    <svg
      width="16"
      height="16"
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      stroke-width="2"
      aria-hidden="true"
    >
      <path d="M9 6h12M9 12h12M9 18h12M2 5l2 2 3-4M2 11l2 2 3-4M2 17l2 2 3-4" />
    </svg>
    <span v-if="store.active.length">{{ store.active.length }}</span>
  </button>
  <Modal
    v-model:open="open"
    title="service.jobs"
    size="drawer"
    :submit="false"
    cancel-text="common.close"
  >
    <div class="flex flex-col gap-12">
      <template v-for="recent in [false, true]" :key="String(recent)">
        <strong>{{ t(recent ? 'service.recent' : 'service.active') }}</strong>
        <article
          v-for="job in store.items.filter((j) => !!j.finishedAt === recent)"
          :key="job.id"
          class="surface-inset p-12 flex flex-col gap-6"
        >
          <div>
            {{ t('service.' + job.kind) }} · {{ t('service.' + job.state) }} ·
            {{ t('service.' + job.phase) }}
          </div>
          <span v-if="job.kind === 'coreUpgrade' && job.resultCode">{{
            t('upgrade.' + job.resultCode)
          }}</span>
          <small
            >{{ new Date(job.startedAt).toLocaleString() }}
            {{ job.finishedAt ? ' – ' + new Date(job.finishedAt).toLocaleTimeString() : '' }}</small
          >
          <span v-if="job.total"
            >{{ job.completed || 0 }} / {{ job.total }} ·
            {{ t('service.failures', [job.failed || 0]) }}</span
          >
          <div class="flex gap-8">
            <Button size="small" @click="details(job.id, job.kind)">{{
              t('service.details')
            }}</Button>
            <Button
              v-if="job.cancellable"
              size="small"
              :disabled="job.state === 'cancelling'"
              @click="store.cancel(job.id)"
              >{{ t('common.cancel') }}</Button
            >
          </div>
        </article>
      </template>
    </div>
  </Modal>
</template>
<style scoped>
.jobs {
  border: 0;
  background: transparent;
  display: flex;
  align-items: center;
  gap: 3px;
  cursor: pointer;
  color: inherit;
  padding: 5px;
}
</style>
