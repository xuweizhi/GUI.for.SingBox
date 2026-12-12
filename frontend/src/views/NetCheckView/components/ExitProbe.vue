<script setup lang="ts">
import { ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'

import { invokeBridge } from '@/bridge/browser/shared/webui'
type Report = {
  runtimeRevision?: string
  ip?: string
  chain?: string[]
  country?: string
  region?: string
  asn?: number
  isp?: string
  checkedAt: number
  error?: string
}
const emit = defineEmits<{ result: [value?: Report] }>()
const props = defineProps<{ names: string[]; selected?: string; group: string }>()
const { t } = useI18n()
const family = ref(4)
const proxy = ref('')
const busy = ref(false)
const result = ref<Report>()
watch(result, (value) => emit('result', value))
let revision = 0
watch(
  [() => props.group, () => props.names],
  ([group, names], [previous]) => {
    if (group !== previous) {
      revision++
      result.value = undefined
    }
    if (group !== previous || !names.includes(proxy.value))
      proxy.value =
        (props.selected && names.includes(props.selected) ? props.selected : names[0]) || ''
  },
  { immediate: true },
)
watch([family, proxy], () => {
  revision++
  result.value = undefined
})
async function check() {
  if (busy.value || !proxy.value) return
  const request = ++revision
  busy.value = true
  result.value = undefined
  try {
    const r = await invokeBridge<Report>('ProbeExit', [
      { proxy: proxy.value, family: family.value },
    ])
    if (request === revision) result.value = r
  } catch {
    if (request === revision) result.value = { error: 'offline', checkedAt: Date.now() }
  } finally {
    busy.value = false
  }
}
</script>
<template>
  <details v-if="names.length" class="probe mb-12 rounded-8 text-12">
    <summary class="cursor-pointer font-bold">{{ t('exitProbe.title') }}</summary>
    <div class="flex flex-wrap items-center gap-8 mt-10">
      <select v-model="proxy" class="node" :aria-label="t('exitProbe.node')" :disabled="busy">
        <option v-for="name in names" :key="name" :value="name">{{ name }}</option>
      </select>
      <select v-model.number="family" :aria-label="t('exitProbe.family')" :disabled="busy">
        <option :value="4">IPv4</option>
        <option :value="6">IPv6</option>
      </select>
      <Button
        type="primary"
        size="small"
        :disabled="busy || !proxy"
        :loading="busy"
        @click="check"
        >{{ t('exitProbe.check') }}</Button
      >
    </div>
    <div class="mt-6 text-muted">
      {{ t('exitProbe.disclosure', ['api-ipv' + family + '.ip.sb', 'api.ip.sb']) }}
    </div>
    <div class="mt-8 break-all" aria-live="polite">
      <template v-if="result">
        <div v-if="result.error" class="text-danger">{{ t('exitProbe.' + result.error) }}</div>
        <template v-else>
          <strong class="text-16">{{ result.ip }}</strong>
          <div>
            {{
              [result.country, result.region, result.isp, result.asn ? 'AS' + result.asn : '']
                .filter(Boolean)
                .join(' · ') || t('exitProbe.noGeo')
            }}
          </div>
        </template>
        <div v-if="result.chain?.length">
          {{ t('exitProbe.chain') }} · {{ result.chain.join(' → ') }}
        </div>
        <time class="text-muted">{{ new Date(result.checkedAt).toLocaleString() }}</time>
      </template>
    </div>
  </details>
</template>
<style scoped>
.probe {
  border: 1px solid var(--surface-border);
  padding: 10px 12px;
}
select {
  max-width: 100%;
  min-width: 0;
  cursor: pointer;
  font: inherit;
  color: inherit;
  background: var(--surface-bg);
  padding: 6px;
  border: 1px solid var(--surface-border);
  border-radius: 6px;
}
.node {
  flex: 1 1 150px;
}
option {
  background: var(--dropdown-bg);
}
</style>
