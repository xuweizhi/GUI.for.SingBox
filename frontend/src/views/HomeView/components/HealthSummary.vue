<script setup lang="ts">
import { useI18n } from 'vue-i18n'

import type { summarizeHealth } from '../nodeHealth'
defineProps<{ health: ReturnType<typeof summarizeHealth>; recommend?: boolean }>()
const { t } = useI18n()
</script>
<template>
  <div v-if="health.total" class="text-12 text-muted" style="overflow-wrap: anywhere">
    {{
      t('home.nodes.health', [
        health.success,
        health.total,
        health.failed,
        health.untested,
        health.expired,
        health.busy,
      ])
    }}
    <div v-if="recommend && health.recommended.length" class="mt-4">
      {{ t('home.nodes.recommended') }} ·
      {{ health.recommended.map((n) => n.name + ' ' + n.delay + ' ms').join(' · ') }}
    </div>
  </div>
</template>
