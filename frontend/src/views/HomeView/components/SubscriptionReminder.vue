<script setup lang="ts">
import sha256 from 'crypto-js/sha256'
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'

import { useSubscriptionAlerts } from '@/hooks/useSubscriptionAlerts'
import { useSubscribesStore } from '@/stores'
const { t } = useI18n()
const store = useSubscribesStore()
const alerts = useSubscriptionAlerts(() => store.subscribes)
const key = 'gfs.subscription.reminder'
const dismissed = ref('')
try {
  dismissed.value = localStorage.getItem(key) || ''
} catch {
  /* private browsing */
}
const active = computed(() => store.subscribes.filter((s) => alerts.value[s.id]?.warnings.length))
const signature = computed(() =>
  sha256(
    JSON.stringify(
      active.value
        .map((s) => JSON.stringify([s.id, s.expire, s.total, alerts.value[s.id]!.warnings]))
        .sort(),
    ),
  ).toString(),
)
function dismiss() {
  dismissed.value = signature.value
  try {
    localStorage.setItem(key, dismissed.value)
  } catch {
    /* session only */
  }
}
</script>
<template>
  <div
    v-if="active.length && dismissed !== signature"
    class="reminder flex items-center gap-8 px-12 py-8 mb-8 rounded-8 text-12"
    role="status"
  >
    <RouterLink to="/subscriptions" class="flex-1 min-w-0 break-all"
      >{{ t('subscribes.alerts.reminder', [active.length]) }} · {{ active[0]!.name }} ·
      {{
        alerts[active[0]!.id]!.warnings.map((w) => t('subscribes.alerts.' + w)).join(' · ')
      }}</RouterLink
    >
    <Button type="link" size="small" @click="dismiss">{{ t('subscribes.alerts.dismiss') }}</Button>
  </div>
</template>
<style scoped>
.reminder {
  background: color-mix(in srgb, #e59b24 14%, var(--card-bg));
  border: 1px solid #e59b2455;
}
.reminder a {
  color: inherit;
}
</style>
