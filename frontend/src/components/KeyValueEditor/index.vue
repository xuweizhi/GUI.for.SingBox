<script lang="ts" setup>
import { computed, ref, watch } from 'vue'

import { registerKeyValidation } from '@/hooks/useKeyValidation'

interface Props {
  kind?: 'env' | 'header' | 'key'
  modelValue?: Recordable
  placeholder?: [string, string]
}

const props = withDefaults(defineProps<Props>(), {
  kind: 'key',
  modelValue: () => ({}),
  placeholder: () => ['key', 'value'],
})

const emit = defineEmits(['change', 'update:modelValue'])

const entries = ref<[string, string][]>(
  Object.entries(props.modelValue).map(([k, v]) => [k, String(v ?? '')]),
)

const handleDel = (i: number) => {
  entries.value.splice(i, 1)
  emitUpdate()
}

const handleAdd = () => {
  entries.value.push(['', ''])
  emitUpdate()
}

const validationError = computed(() => {
  const seen = new Set<string>()
  for (const [key, value] of entries.value) {
    if (
      !key.trim() ||
      key.includes('\0') ||
      (props.kind === 'env' && (key.includes('=') || value.includes('\0'))) ||
      (props.kind === 'header' &&
        (!/^[!#$%&'*+.^_`|~0-9A-Za-z-]+$/.test(key) || /[\r\n]/.test(value)))
    ) {
      return 'common.invalidKey'
    }
    const normalized = props.kind === 'header' ? key.toLowerCase() : key
    if (seen.has(normalized)) return 'common.duplicateKey'
    seen.add(normalized)
  }
  return ''
})
registerKeyValidation(validationError)
defineExpose({ validationError })

watch(
  () => props.modelValue,
  (val) => {
    if (
      validationError.value ||
      JSON.stringify(Object.fromEntries(entries.value)) !== JSON.stringify(val)
    ) {
      entries.value = Object.entries(val).map(([k, v]) => [k, String(v ?? '')])
    }
  },
  { deep: true },
)

const emitUpdate = () => {
  if (validationError.value) return
  const obj = Object.fromEntries(entries.value)
  if (JSON.stringify(obj) === JSON.stringify(props.modelValue)) return
  emit('update:modelValue', obj)
  emit('change', obj)
}
</script>

<template>
  <div class="gui-kv-editor flex w-full flex-col gap-6">
    <div v-for="(entry, i) in entries" :key="i" class="flex items-center gap-6">
      <Input
        v-model="entry[0]"
        :placeholder="placeholder[0]"
        auto-size
        class="flex-1"
        @change="emitUpdate"
        @submit="emitUpdate"
      />
      <span class="text-muted text-12 shrink-0" aria-hidden="true">:</span>
      <Input
        v-model="entry[1]"
        :placeholder="placeholder[1]"
        auto-size
        class="flex-1"
        @change="emitUpdate"
        @submit="emitUpdate"
      />
      <Button
        type="text"
        size="small"
        :icon-size="14"
        icon="delete"
        :aria-label="$t('common.delete')"
        class="shrink-0 text-danger"
        @click="handleDel(i)"
      />
    </div>
    <span v-if="validationError" role="alert" class="text-danger">{{ $t(validationError) }}</span>
    <Button type="normal" size="small" icon="add" :aria-label="$t('common.add')" @click="handleAdd">
      {{ $t('common.add') }}
    </Button>
  </div>
</template>

<style lang="less" scoped>
.gui-kv-editor {
  width: 100%;
  max-width: 100%;
  min-width: 0;
}
</style>
