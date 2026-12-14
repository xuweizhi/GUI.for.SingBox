<script setup lang="ts">
import { ref, onMounted } from 'vue'
import { useI18n } from 'vue-i18n'

import {
  ListWebSessions,
  RevokeWebSession,
  RevokeOtherWebSessions,
  GetRuntimeStatus,
  type WebSession,
} from '@/bridge/browser/go/bridge/App'

import { confirm } from '@/utils'
const { t } = useI18n()
const sessions = ref<WebSession[]>([])
const status = ref<Awaited<ReturnType<typeof GetRuntimeStatus>>>()
const error = ref(false)
async function reload() {
  try {
    ;[sessions.value, status.value] = await Promise.all([ListWebSessions(), GetRuntimeStatus()])
    error.value = false
  } catch {
    error.value = true
  }
}
async function revoke(id?: string) {
  try {
    await confirm('service.manage', t('service.confirm'))
  } catch {
    return
  }
  try {
    sessions.value = await (id ? RevokeWebSession(id) : RevokeOtherWebSessions())
    error.value = false
  } catch {
    error.value = true
  }
}
onMounted(reload)
</script>
<template>
  <div class="flex flex-col gap-12">
    <div class="flex flex-wrap gap-8 items-center">
      <strong>{{ t('service.manage') }}</strong
      ><Button @click="reload">{{ t('service.refresh') }}</Button>
    </div>
    <div v-if="status">
      {{ t(status.running ? 'common.coreRunning' : 'common.coreStopped') }} ·
      {{ t(status.scheduler ? 'service.scheduler' : 'service.schedulerStopped') }} ·
      {{ t(status.worker ? 'service.worker' : 'service.degraded') }}
      <strong v-if="status.recovery">{{ t('service.recoveryFailed') }}</strong>
    </div>
    <p>{{ t('service.policy') }}</p>
    <div v-if="error" role="alert">{{ t('service.error') }}</div>
    <Button :disabled="!sessions.some((s) => !s.current)" @click="revoke()">{{
      t('service.others')
    }}</Button>
    <section v-for="s in sessions" :key="s.id" class="surface-inset p-12 flex flex-col gap-6">
      <div>
        {{ s.id.slice(0, 8) }} <strong v-if="s.current">{{ t('service.current') }}</strong>
      </div>
      <small>{{
        t(
          'service.times',
          [s.created, s.seen, s.expires].map((x) => new Date(x).toLocaleString()),
        )
      }}</small>
      <Button v-if="!s.current" size="small" @click="revoke(s.id)">{{
        t('service.revoke')
      }}</Button>
    </section>
  </div>
</template>
