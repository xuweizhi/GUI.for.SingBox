<script lang="ts" setup>
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'

import { DraggableOptions } from '@/constant/app'
import { RulesetFormatOptions, RulesetTypeOptions } from '@/constant/kernel'
import { DefaultRouteRuleset } from '@/constant/profile'
import { RulesetFormat, RulesetType } from '@/enums/kernel'
import { useBool } from '@/hooks'
import { useRulesetsStore } from '@/stores'
import { deepClone, isValidJson, message } from '@/utils'
import {
  inspectRulesets,
  draftRulesetChange,
  type RulesetReference,
} from '@/utils/rulesetReferences'

interface Props {
  route: App.Profile['route']
  dns: App.Dns
  inbounds?: App.Inbound[]
  outboundOptions: { label: string; value: string }[]
}

const props = defineProps<Props>()
const emit = defineEmits<{ locate: [ref: RulesetReference] }>()

const model = defineModel<App.ProfileRuleSet[]>({ required: true })

let rulesetId = 0
const fields = ref<App.ProfileRuleSet>(DefaultRouteRuleset())

const { t } = useI18n()
const [showEditModal] = useBool(false)
const rulesetsStore = useRulesetsStore()

const deleting = ref(false)
const replacement = ref('')
let baseline = ''
const version = () =>
  JSON.stringify([props.route, props.dns, props.inbounds, rulesetsStore.rulesets])
const current = computed(() => model.value.find((row) => row.id === fields.value.id))
const impact = computed(() => inspectRulesets(props))
const references = computed(() =>
  impact.value.references.filter((r) => r.definitionId === current.value?.id && current.value),
)
const paths = computed(() => [
  ...new Map(references.value.map((r) => [r.section + '-' + r.index, r])).values(),
])
const locate = (item: RulesetReference) => {
  showEditModal.value = false
  deleting.value = false
  emit('locate', item)
}
const checkBaseline = () => {
  if (version() === baseline) return true
  message.warn('profileSimple.rulesetConflict')
  return false
}
const applyEdit = (deletion: boolean) => {
  if (!checkBaseline()) return false
  if (deletion && references.value.length && !replacement.value) {
    message.warn('profileSimple.rulesetReplacement')
    return false
  }
  try {
    draftRulesetChange(
      props,
      fields.value.id,
      deletion ? { replaceWith: replacement.value } : { definition: deepClone(fields.value) },
    ).apply()
  } catch {
    message.error('profileSimple.rulesetBlocked')
    return false
  }
}

const handleAdd = () => {
  baseline = version()
  rulesetId = -1
  fields.value = DefaultRouteRuleset()
  showEditModal.value = true
}

defineExpose({ handleAdd })

const handleAddEnd = () => {
  fields.value.tag = fields.value.tag.trim()
  if (!fields.value.tag) {
    message.warn('workspace.required')
    return false
  }
  if (fields.value.type === RulesetType.Local && !fields.value.path) {
    message.warn('workspace.required')
    return false
  }
  if (fields.value.type === RulesetType.Remote && !fields.value.url.trim()) {
    message.warn('workspace.required')
    return false
  }
  if (fields.value.type === RulesetType.Inline && !isValidJson(fields.value.rules)) {
    message.error('kernel.route.rules.invalid')
    return false
  }
  if (model.value.some((r) => r.tag === fields.value.tag && r.id !== fields.value.id)) {
    message.warn(t('profileSimple.duplicateTag', [fields.value.tag, 'route.rule_set']))
    return false
  }
  if (rulesetId !== -1) return applyEdit(false)
  if (!checkBaseline()) return false
  model.value.unshift(deepClone(fields.value))
}

const handleEdit = (index: number) => {
  baseline = version()
  rulesetId = index
  fields.value = deepClone(model.value[index]!)
  showEditModal.value = true
}

const handleDelete = (index: number) => {
  baseline = version()
  fields.value = deepClone(model.value[index]!)
  replacement.value = ''
  deleting.value = true
}

const showLost = () => message.warn('kernel.route.rule_set.notFound')

const hasLost = (ruleset: App.ProfileRuleSet) => {
  if (ruleset.type !== RulesetType.Local || ruleset.native_path) return false
  return !rulesetsStore.getRulesetById(ruleset.path)
}

const handleUse = (ruleset: any) => {
  delete fields.value.native_path
  fields.value.path = ruleset.id
  fields.value.tag = ruleset.name
  fields.value.format = ruleset.format
}
</script>

<template>
  <Empty v-if="model.length === 0">
    <template #description>
      <Button icon="add" type="primary" size="small" @click="handleAdd">
        {{ t('common.add') }}
      </Button>
    </template>
  </Empty>

  <template v-else>
    <div class="flex justify-end mb-8">
      <Button icon="add" type="primary" size="small" @click="handleAdd">
        {{ t('common.add') }}
      </Button>
    </div>

    <div v-draggable="[model, DraggableOptions]">
      <Card v-for="(ruleset, index) in model" :key="ruleset.id" flush class="mb-6">
        <div class="flex items-center py-6 gap-6">
          <Icon icon="drag" :size="15" color="var(--muted-color)" class="cursor-move shrink-0" />
          <div class="font-bold flex items-center flex-wrap gap-4 flex-1 min-w-0">
            <Button
              v-if="hasLost(ruleset)"
              v-tips="'kernel.route.rule_set.notFound'"
              icon="warn"
              icon-color="var(--warning-color)"
              type="text"
              size="small"
              @click="showLost"
            />
            <Tag color="cyan">{{ ruleset.tag }}</Tag>
            <Tag>
              {{ t('kernel.route.rule_set.type.' + ruleset.type) }}
              {{
                t(
                  'kernel.route.rule_set.format.' +
                    (ruleset.type === RulesetType.Inline ? RulesetFormat.Source : ruleset.format),
                )
              }}
            </Tag>
            <template v-if="ruleset.type === RulesetType.Inline">
              <span class="text-12 text-muted font-mono break-all">{{ ruleset.rules }}</span>
            </template>
          </div>
          <div class="ml-auto flex items-center gap-2 shrink-0">
            <Button
              icon="edit"
              type="text"
              size="small"
              :aria-label="t('common.edit')"
              @click="handleEdit(index)"
            />
            <Button
              icon="delete"
              icon-color="var(--danger-color)"
              type="text"
              size="small"
              :aria-label="t('common.delete')"
              @click="handleDelete(index)"
            />
          </div>
        </div>
      </Card>
    </div>
  </template>

  <Modal v-model:open="deleting" title="common.delete" :on-ok="() => applyEdit(true)">
    <p>{{ t('common.confirmDelete', [fields.tag]) }}</p>
    <div v-if="impact.uncertain" role="alert">{{ t('profileSimple.rulesetBlocked') }}</div>
    <template v-if="references.length">
      <p>{{ t('profileSimple.rulesetReplacement') }}</p>
      <Select
        v-model="replacement"
        :options="
          model
            .filter((row) => row.id !== fields.id)
            .map((row) => ({ label: row.tag, value: row.id }))
        "
      />
      <div class="flex flex-col gap-4">
        <Button v-for="entry in references" :key="entry.path" type="link" @click="locate(entry)"
          >{{ entry.path }} {{ entry.active ? '' : t('common.disabled') }}</Button
        >
      </div>
    </template>
  </Modal>

  <Modal
    v-model:open="showEditModal"
    :on-ok="handleAddEnd"
    size="drawer"
    title="kernel.route.tab.rule_set"
  >
    <div class="form-item">
      {{ t('kernel.route.rule_set.tag') }}
      <Input v-model="fields.tag" autofocus />
    </div>
    <template v-if="current && current.tag !== fields.tag">
      <p v-if="impact.uncertain" role="alert">{{ t('profileSimple.rulesetBlocked') }}</p>
      <details v-else-if="paths.length" open>
        <summary>
          {{
            t('profileSimple.rulesetRename', [
              paths.filter((r) => r.section === 'route').length,
              paths.filter((r) => r.section === 'dns').length,
              paths.filter((r) => r.section === 'inbounds').length,
              paths.filter((r) => !r.active).length,
            ])
          }}
        </summary>
        <div v-for="entry in references" :key="entry.path">
          {{ entry.path }} {{ entry.active ? '' : t('common.disabled') }}
        </div>
      </details>
    </template>
    <div class="form-item">
      {{ t('kernel.route.rule_set.type.name') }}
      <Radio v-model="fields.type" :options="RulesetTypeOptions" />
    </div>
    <template v-if="fields.type === RulesetType.Local">
      <Divider>{{ t('kernel.route.tab.rule_set') }}</Divider>
      <Empty
        v-if="rulesetsStore.rulesets.length === 0"
        :description="t('kernel.route.rule_set.empty')"
      />
      <div v-else class="responsive-card-grid">
        <Card
          v-for="ruleset in rulesetsStore.rulesets"
          :key="ruleset.id"
          v-tips="ruleset.path"
          :title="ruleset.name"
          :selected="fields.path === ruleset.id"
          interactive
          @click="handleUse(ruleset)"
        >
          <div class="text-12 text-muted break-all">
            {{ ruleset.path }}
          </div>
        </Card>
      </div>
    </template>
    <template v-else-if="fields.type === RulesetType.Remote">
      <div class="form-item">
        {{ t('kernel.route.rule_set.format.name') }}
        <Radio v-model="fields.format" :options="RulesetFormatOptions" />
      </div>
      <div class="form-item">
        {{ t('kernel.route.rule_set.url') }}
        <Input v-model="fields.url" />
      </div>
      <div class="form-item">
        {{ t('kernel.route.rule_set.download_detour') }}
        <Select v-model="fields.download_detour" :options="outboundOptions" clearable />
      </div>
      <div class="form-item">
        {{ t('kernel.route.rule_set.update_interval') }}
        <Input v-model="fields.update_interval" editable />
      </div>
    </template>
    <template v-else-if="fields.type === RulesetType.Inline">
      <CodeEditor v-model="fields.rules" lang="json" editable />
    </template>
  </Modal>
</template>
