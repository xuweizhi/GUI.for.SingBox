<script setup lang="ts">
import { ref, onMounted } from 'vue'
import { useI18n } from 'vue-i18n'

import { GetCoreUpgradeStatus, type UpgradeStatus } from '@/bridge/browser/go/bridge/App'

import { useWebuiAuthStore } from '@/stores/webuiAuth'

const auth = useWebuiAuthStore()
const { t } = useI18n()
const records = ref<UpgradeStatus[]>([])
const failed = ref(false)
const refresh = () => window.location.reload()
onMounted(async () => {
  const result = await Promise.allSettled(['main', 'alpha'].map(GetCoreUpgradeStatus))
  for (const item of result) {
    if (item.status === 'rejected') failed.value = true
    else if (item.value.recovery) records.value.push(item.value)
  }
})
</script>
<template>
  <main class="h-full overflow-y-auto p-16">
    <section class="surface-inset p-16 flex flex-col gap-12 recovery">
      <h1 class="text-18 font-bold">{{ t('upgrade.recovery') }}</h1>
      <p>{{ t('upgrade.readonly') }}</p>
      <p v-if="failed" role="alert">{{ t('upgrade.unavailable') }}</p>
      <article v-for="record in records" :key="record.branch" class="break-all">
        <strong
          >{{ record.branch }} · {{ record.recovery?.phase }} · PID
          {{ record.recovery?.originalPid || '—' }}</strong
        >
        <p>SHA-256 {{ record.recovery?.oldDigest || '—' }} → {{ record.recovery?.newDigest }}</p>
        <p v-if="record.recovery?.filesRestored">{{ t('upgrade.filesRestored') }}</p>
        <p v-if="record.recovery?.restartRequired">{{ t('upgrade.restartRequired') }}</p>
      </article>
      <div class="flex flex-wrap gap-8">
        <Button type="primary" @click="refresh">{{ t('service.refresh') }}</Button>
        <Button @click="auth.logout()">{{ t('auth.signOut') }}</Button>
      </div>
    </section>
  </main>
</template>
<style scoped>
.recovery {
  max-width: 640px;
  margin: 10vh auto 0;
  overflow-wrap: anywhere;
}
</style>
