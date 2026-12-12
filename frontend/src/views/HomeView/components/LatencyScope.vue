<script setup lang="ts">
import { useI18n } from 'vue-i18n'

import type { TestScope } from '../latencyTargets'
defineProps<{ visible: number; failed: number }>()
const emit = defineEmits<{ run: [scope: TestScope] }>()
const { t } = useI18n()
function choose(e: Event) {
  const el = e.target as HTMLSelectElement
  if (el.value === 'visible' || el.value === 'failed') emit('run', el.value)
  el.value = ''
}
</script>
<template>
  <select
    class="scope"
    data-action="test-scope"
    :aria-label="t('home.nodes.range')"
    :title="t(visible ? 'home.nodes.range' : 'home.nodes.noTargets')"
    :disabled="!visible"
    @change="choose"
  >
    <option disabled selected value="">{{ t('home.nodes.range') }}</option>
    <option value="visible" :disabled="!visible">
      {{ t('home.nodes.visible') }} ({{ visible }})
    </option>
    <option value="failed" :disabled="!failed">{{ t('home.nodes.failed') }} ({{ failed }})</option>
  </select>
</template>
<style scoped>
.scope {
  font: inherit;
  font-size: 12px;
  width: 8em;
  flex: 0 0 auto;
  max-width: 100%;
  padding: 5px 4px;
  background: var(--surface-bg);
  color: var(--card-color);
  border: 1px solid var(--surface-border);
  border-radius: 6px;
}
.scope:disabled {
  opacity: 0.55;
}
option {
  background: var(--dropdown-bg);
}
</style>
