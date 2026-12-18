<script setup lang="ts">
import { useI18n } from 'vue-i18n'

import type { SubscriptionOutcome } from '@/bridge/app'

import ReviewSelectionButton from './ReviewSelectionButton.vue'
defineProps<{ summary: SubscriptionOutcome }>()
const { t } = useI18n()
</script>
<template>
  <div class="flex flex-col gap-4 text-12">
    <span v-if="summary.commit !== 'unknown'">
      {{
        t('subscribes.apply.totals', [
          summary.counts.saved,
          summary.counts.failed,
          summary.counts.skipped,
          summary.counts.uncommitted,
        ])
      }}
      <template v-if="summary.counts.unchanged">
        · {{ t('subscribes.apply.noDiff', [summary.counts.unchanged]) }}</template
      >
    </span>
    <strong v-if="summary.code">{{ t('subscribes.apply.' + summary.code) }}</strong>
    <span v-if="summary.application?.reason && summary.application.reason !== summary.code">{{
      t('subscribes.apply.' + summary.application.reason)
    }}</span>
    <span
      v-if="
        summary.application?.tested || summary.application?.failed || summary.application?.skipped
      "
    >
      {{
        t('subscribes.apply.checks', [
          summary.application.tested || 0,
          summary.application.failed || 0,
          summary.application.skipped || 0,
        ])
      }}
    </span>
    <span v-if="summary.application?.selection">{{
      t('subscribes.apply.' + summary.application.selection)
    }}</span>
    <div v-if="summary.application?.reason?.startsWith('selection')"><ReviewSelectionButton /></div>
    <span v-if="summary.historyUnavailable">{{ t('subscribes.apply.logUnavailable') }}</span>
  </div>
</template>
