<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'

import {
  conditionOptions,
  logicalFields,
  logicalPreview,
  logicalSummary,
  parseLogical,
  serializeLogical,
  type LogicalContext,
  type LogicalField,
  type LogicalOption,
} from '@/utils/logicalRules'

const props = defineProps<{
  context: LogicalContext
  rule: App.Rule | App.DnsRule
  outbounds: LogicalOption[]
  servers: LogicalOption[]
}>()
const { t } = useI18n()
const source = ref(props.rule.payload)
const read = () => parseLogical(source.value, props.context, true)
const draft = ref(read())
const initial = ref(JSON.stringify(draft.value))
const raw = ref(!draft.value)
const preview = computed(() => {
  try {
    const current = draft.value
    if (!raw.value && current) {
      const obj = serializeLogical(current, props.context)
      // Preserve whitespace and key order when no condition was changed.
      return {
        text:
          JSON.stringify(current) === initial.value ? source.value : JSON.stringify(obj, null, 2),
      }
    }
    const parsed = JSON.parse(source.value)
    if (!parsed || Array.isArray(parsed) || typeof parsed !== 'object') throw new Error('json')
    if (parsed.type === 'logical' && (!Array.isArray(parsed.rules) || !parsed.rules.length))
      throw new Error('emptyGroup')
    const outerFields =
      parsed.type === 'logical'
        ? ['action', 'invert'].filter((field) => Object.hasOwn(parsed, field))
        : []
    return { text: source.value, outerFields }
  } catch (error) {
    const code = error instanceof Error ? error.message : ''
    return {
      error:
        code === 'emptyGroup'
          ? t('logicalRules.empty')
          : code.startsWith('rules[')
            ? t(code.includes('].port') ? 'logicalRules.invalidPort' : 'logicalRules.invalid', [
                code,
              ])
            : t('kernel.route.rules.invalid'),
    }
  }
})
const finalJson = computed(() => {
  if (!preview.value.text) return ''
  try {
    return logicalPreview(preview.value.text, props.rule, props.outbounds, props.servers)
  } catch {
    return ''
  }
})
const description = computed(() => logicalSummary(preview.value.text || source.value, t))
const canVisualize = computed(() => !!read())
const switchMode = () => {
  if (raw.value) {
    const parsed = read()
    if (!parsed) return
    draft.value = parsed
    initial.value = JSON.stringify(parsed)
  } else {
    if (!preview.value.text) return
    source.value = preview.value.text
  }
  raw.value = !raw.value
}
const add = () => draft.value?.rules.push({ field: 'domain_suffix', array: false, values: [''] })
const changeField = (index: number, event: Event) => {
  const field = (event.target as HTMLSelectElement).value as LogicalField
  draft.value!.rules[index] = {
    ...draft.value!.rules[index]!,
    field,
    array: field === 'inbound' || field === 'rule_set',
    values: [field === 'network' ? 'tcp' : ''],
  }
}
defineExpose({ validated: () => preview.value.text })
</script>

<template>
  <section class="logical" data-testid="logical-editor">
    <header>
      <strong>{{ t('logicalRules.title') }}</strong>
      <Button
        v-if="!raw || canVisualize"
        type="text"
        size="small"
        :disabled="!raw && !preview.text"
        @click="switchMode"
      >
        {{ t(raw ? 'logicalRules.visual' : 'logicalRules.json') }}
      </Button>
    </header>
    <template v-if="draft && !raw">
      <Radio
        v-model="draft.mode"
        :options="[
          { label: 'logicalRules.and', value: 'and' },
          { label: 'logicalRules.or', value: 'or' },
        ]"
      />
      <fieldset v-for="(row, i) in draft.rules" :key="i">
        <legend>{{ t('logicalRules.condition', [i + 1]) }}</legend>
        <header>
          <select
            :value="row.field"
            :aria-label="t('logicalRules.field', [i + 1])"
            @change="changeField(i, $event)"
          >
            <option v-for="field in logicalFields(context.section)" :key="field" :value="field">
              {{ t('kernel.rules.type.' + field) }}
            </option>
          </select>
          <label
            ><input v-model="row.invert" type="checkbox" /> {{ t('logicalRules.exclude') }}</label
          >
          <Button
            type="text"
            size="small"
            icon="delete"
            :aria-label="t('logicalRules.remove', [i + 1])"
            @click="draft.rules.splice(i, 1)"
          />
        </header>
        <div v-for="(_, j) in row.values" :key="j" class="value">
          <select
            v-if="conditionOptions(row.field, context)"
            v-model="row.values[j]"
            :aria-label="t('logicalRules.value', [i + 1, j + 1])"
          >
            <option value="" disabled>{{ t('workspace.required') }}</option>
            <option
              v-for="option in conditionOptions(row.field, context)"
              :key="option.value"
              :value="option.value"
            >
              {{ option.label }}
            </option>
          </select>
          <input
            v-else
            v-model="row.values[j]"
            :aria-label="t('logicalRules.value', [i + 1, j + 1])"
            :inputmode="row.field === 'port' ? 'numeric' : 'text'"
            :placeholder="row.field === 'port' ? '1–65535' : 'example.test'"
          />
          <Button
            v-if="row.values.length > 1"
            type="text"
            icon="delete"
            size="small"
            :aria-label="t('logicalRules.removeValue', [j + 1])"
            @click="row.values.splice(j, 1)"
          />
        </div>
        <Button size="small" type="link" @click="row.values.push('')">{{
          t('logicalRules.addValue')
        }}</Button>
      </fieldset>
      <Button size="small" icon="add" @click="add">{{ t('logicalRules.add') }}</Button>
    </template>
    <template v-else>
      <p v-if="!canVisualize" class="text-secondary">{{ t('logicalRules.jsonOnly') }}</p>
      <CodeEditor v-model="source" editable lang="json" class="w-full" />
      <p v-if="preview.outerFields?.length" role="status">
        {{ t('logicalRules.outerFields', [preview.outerFields.join(', ')]) }}
      </p>
    </template>
    <p v-if="preview.error" role="alert" class="text-danger">{{ preview.error }}</p>
    <p v-else-if="description">
      {{ rule.invert ? t('logicalRules.invert') + ' · ' : '' }}{{ description }}
    </p>
    <details v-if="finalJson">
      <summary>{{ t('logicalRules.preview') }}</summary>
      <pre>{{ finalJson }}</pre>
    </details>
  </section>
</template>

<style scoped lang="less">
.logical {
  display: grid;
  grid-template-columns: minmax(0, 1fr);
  gap: 10px;
  margin-block: 12px;
  overflow-wrap: anywhere;
  header,
  .value,
  label {
    display: flex;
    align-items: center;
    gap: 8px;
    flex-wrap: wrap;
  }
  header {
    justify-content: space-between;
  }
  fieldset {
    min-width: 0;
    border: 1px solid var(--surface-border);
    border-radius: 8px;
    padding: 8px 12px;
  }
  legend {
    font-weight: 600;
    padding-inline: 4px;
  }
  .value {
    margin-block: 6px;
  }
  select,
  .value input {
    min-width: 0;
    max-width: 100%;
    background: var(--bg-color, transparent);
    color: inherit;
    border: 1px solid var(--surface-border);
    border-radius: 6px;
    padding: 7px;
    flex: 1 1 105px;
  }
  @media (max-width: 480px) {
    fieldset header select {
      flex-basis: 100%;
    }
  }
  select option {
    background: Canvas;
    color: CanvasText;
  }
  summary {
    cursor: pointer;
  }
  pre {
    font-size: 12px;
    max-height: 260px;
    overflow: auto;
    white-space: pre-wrap;
  }
}
</style>
