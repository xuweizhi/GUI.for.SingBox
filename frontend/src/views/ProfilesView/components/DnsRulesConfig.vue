<script lang="ts" setup>
import { computed, ref, useTemplateRef } from 'vue'
import { useI18n } from 'vue-i18n'

import { DraggableOptions } from '@/constant/app'
import {
  DnsRuleTypeOptions,
  DnsRuleActionOptions,
  DnsRuleActionRejectOptions,
  DomainStrategyOptions,
} from '@/constant/kernel'
import { DefaultDnsRule } from '@/constant/profile'
import {
  RuleType,
  ClashMode,
  RulesetType,
  RulesetFormat,
  RuleAction,
  RuleActionReject,
  Strategy,
} from '@/enums/kernel'
import { useBool } from '@/hooks'
import { deepClone, isValidJson, message } from '@/utils'
import { startLogical, logicalSummary, type LogicalContext } from '@/utils/logicalRules'

import LogicalRuleEditor from './LogicalRuleEditor.vue'

interface Props {
  inboundOptions: { label: string; value: string }[]
  outboundOptions: { label: string; value: string }[]
  serversOptions: { label: string; value: string }[]
  ruleSet: App.ProfileRuleSet[]
}

const props = defineProps<Props>()

const model = defineModel<App.DnsRule[]>({ required: true })

let ruleId = 0
const fields = ref<App.DnsRule>(DefaultDnsRule())

const isInsertionPointMissing = computed(
  () => model.value.findIndex((rule) => rule.type === RuleType.InsertionPoint) === -1,
)

const { t } = useI18n()
const [showEditModal] = useBool(false)

const logicalContext = computed<LogicalContext>(() => ({
  section: 'dns',
  inbounds: props.inboundOptions,
  ruleSets: props.ruleSet,
}))
const editorKey = ref(0)
const editor = useTemplateRef('editor')
const combine = () => {
  try {
    const text = startLogical(fields.value, logicalContext.value)
    fields.value.type = RuleType.Inline
    fields.value.payload = text
    editorKey.value++
  } catch {
    message.warn('logicalRules.jsonOnly')
  }
}

const handleAdd = () => {
  editorKey.value++
  ruleId = -1
  fields.value = DefaultDnsRule()
  showEditModal.value = true
}

defineExpose({
  handleAdd,
  editById: (id: string) => {
    const index = model.value.findIndex((row) => row.id === id)
    if (index >= 0) handleEdit(index)
  },
})

const handleAddEnd = () => {
  if (fields.value.type === RuleType.Inline) {
    const text = editor.value?.validated()
    if (editor.value && !text) {
      message.warn('kernel.route.rules.invalid')
      return false
    }
    if (text) fields.value.payload = text
  }
  if (fields.value.type !== RuleType.InsertionPoint) {
    if (!fields.value.payload.trim()) {
      message.warn('workspace.required')
      return false
    }
    if (fields.value.type === RuleType.Inline && !isValidJson(fields.value.payload)) {
      message.error('kernel.route.rules.invalid')
      return false
    }
  }
  if (fields.value.action === RuleAction.Route && !fields.value.server) {
    message.warn('workspace.required')
    return false
  }
  if (
    [RuleAction.RouteOptions, RuleAction.Predefined].includes(fields.value.action as any) &&
    !isValidJson(fields.value.server)
  ) {
    message.error('kernel.route.rules.invalid')
    return false
  }
  if (ruleId !== -1) {
    model.value[ruleId] = fields.value
  } else {
    const index = model.value.findIndex((v) => v.type === RuleType.InsertionPoint)
    if (index !== -1) {
      model.value.splice(index + 1, 0, fields.value)
    } else {
      model.value.unshift(fields.value)
    }
  }
}

const handleEdit = (index: number) => {
  editorKey.value++
  ruleId = index
  fields.value = deepClone(model.value[index]!)
  showEditModal.value = true
}

const handleAddInsertionPoint = () => {
  model.value.unshift({
    id: RuleType.InsertionPoint,
    type: RuleType.InsertionPoint,
    enable: true,
    payload: '',
    action: RuleAction.Route,
    server: '',
    invert: false,
    strategy: Strategy.Default,
    disable_cache: false,
    client_subnet: '',
  })
}

const handleDeleteRule = (index: number) => {
  model.value.splice(index, 1)
}

const updateRuleType = () => {
  const { type } = fields.value
  if (type === RuleType.IpIsPrivate || type === RuleType.IpAcceptAny) fields.value.payload = 'true'
  else if (type === RuleType.ClashMode) fields.value.payload = ClashMode.Global
  else if (type === RuleType.Inline) fields.value.payload = '{}'
  else fields.value.payload = ''
}
const updateRuleAction = () => {
  const { action } = fields.value
  fields.value.disable_cache = false
  fields.value.client_subnet = ''
  fields.value.strategy = Strategy.Default
  if (action === RuleAction.Reject) fields.value.server = RuleActionReject.Default
  else if (action === RuleAction.RouteOptions || action === RuleAction.Predefined)
    fields.value.server = '{}'
  else fields.value.server = action === RuleAction.Route ? props.serversOptions[0]?.value || '' : ''
}

const handleUse = (ruleset: any) => {
  const ids = fields.value.payload.split(',').filter((v) => v)
  const idx = ids.findIndex((v) => v === ruleset.id)
  if (idx === -1) {
    ids.push(ruleset.id)
  } else {
    ids.splice(idx, 1)
  }
  fields.value.payload = ids.join(',')
}

const handleClearRuleset = (ruleset: any) => {
  const ids = ruleset.payload
    .split(',')
    .filter((id: string) => props.ruleSet.some((v) => v.id === id))
  ruleset.payload = ids.join(',')
}

const showLost = () => message.warn('kernel.route.rules.invalid')

const hasLost = (rule: App.DnsRule) => {
  const checkServer = () => {
    if (rule.action === RuleAction.Route) {
      if (!props.serversOptions.find((v) => v.value === rule.server)) {
        return true
      }
      return false
    } else if ([RuleAction.RouteOptions, RuleAction.Predefined].includes(rule.action as any)) {
      return !isValidJson(rule.server)
    } else if (rule.action === RuleAction.Reject) {
      return ![RuleActionReject.Default, RuleActionReject.Drop].includes(rule.server as any)
    }
    return false
  }

  const checkPayload = () => {
    if (rule.type === RuleType.Inbound) {
      return !props.inboundOptions.find((v) => v.value === rule.payload)
    }
    if (rule.type === RuleType.RuleSet) {
      const hasMissingRuleset = rule.payload
        .split(',')
        .some((id) => !props.ruleSet.find((v) => v.id === id))
      return hasMissingRuleset
    }
    if (rule.type === RuleType.Inline) {
      return !isValidJson(rule.payload)
    }
    return !rule.payload
  }

  return checkServer() || checkPayload()
}

const formatRuleParts = (rule: App.DnsRule) => {
  const { type, payload, server, action, invert } = rule
  let displayPayload = type === RuleType.Inline ? (logicalSummary(payload, t) ?? payload) : payload
  if (type === RuleType.RuleSet) {
    displayPayload = rule.payload
      .split(',')
      .map((id) => props.ruleSet.find((v) => v.id === id)?.tag || id)
      .join(', ')
  } else if (type === RuleType.Inbound) {
    displayPayload =
      props.inboundOptions.find((option) => option.value === payload)?.label || payload
  } else if (type === RuleType.Inline && payload.includes('__is_fake_ip')) {
    displayPayload = 'FakeIP'
  }
  const target = server ? props.serversOptions.find((v) => v.value === server)?.label || server : ''
  return { type, payload: displayPayload, action, target, invert }
}

const isRulesetSelected = (id: string) => fields.value.payload.split(',').includes(id)
</script>
<template>
  <Empty v-if="model.length === 0 || (model.length === 1 && !isInsertionPointMissing)">
    <template #description>
      <Button icon="add" type="primary" size="small" @click="handleAdd">
        {{ t('common.add') }}
      </Button>
    </template>
  </Empty>

  <div v-else class="flex justify-end mb-8">
    <Button icon="add" type="primary" size="small" @click="handleAdd">
      {{ t('common.add') }}
    </Button>
  </div>

  <Divider v-if="isInsertionPointMissing">
    <Button type="text" size="small" @click="handleAddInsertionPoint">
      {{ t('kernel.addInsertionPoint') }}
    </Button>
  </Divider>

  <div v-draggable="[model, DraggableOptions]">
    <Card v-for="(rule, index) in model" :key="rule.id" flush class="mb-6">
      <div v-if="rule.type === RuleType.InsertionPoint" class="text-center font-bold">
        <Divider class="cursor-move">
          <Button icon="add" type="text" size="small" @click="handleAdd">
            {{ t('kernel.insertionPoint') }}
          </Button>
        </Divider>
      </div>
      <div v-else class="flex items-start py-6 gap-8">
        <Icon icon="drag" :size="15" color="var(--muted-color)" class="cursor-move shrink-0 mt-2" />
        <div class="shrink-0">
          <Switch v-model="rule.enable" border="square" size="small" />
        </div>
        <div class="flex-1 rule-content flex items-center gap-6 flex-wrap text-13">
          <Button
            v-if="hasLost(rule)"
            v-tips="'kernel.route.rules.invalid'"
            icon="warn"
            icon-color="var(--warning-color)"
            type="text"
            size="small"
            @click="showLost"
          />
          <Tag size="small" color="cyan">{{ formatRuleParts(rule).type }}</Tag>
          <span v-if="formatRuleParts(rule).payload" class="font-mono text-12 break-all">
            {{ formatRuleParts(rule).payload }}
          </span>
          <Tag v-if="formatRuleParts(rule).invert" size="small" color="orange">invert</Tag>
          <span class="text-muted" aria-hidden="true">→</span>
          <Tag
            size="small"
            :color="formatRuleParts(rule).action === RuleAction.Reject ? 'red' : 'blue'"
          >
            {{ formatRuleParts(rule).action }}
          </Tag>
          <Tag v-if="formatRuleParts(rule).target" size="small" color="default">
            {{ formatRuleParts(rule).target }}
          </Tag>
        </div>
        <div class="ml-auto shrink-0 flex items-center gap-2">
          <Button
            v-if="rule.type === RuleType.RuleSet && rule.payload && hasLost(rule)"
            size="small"
            type="text"
            @click="handleClearRuleset(rule)"
          >
            {{ t('common.clear') }}
          </Button>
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
            @click="handleDeleteRule(index)"
          />
        </div>
      </div>
    </Card>
  </div>

  <Modal
    v-model:open="showEditModal"
    size="drawer"
    :on-ok="handleAddEnd"
    title="kernel.dns.tab.rules"
  >
    <div class="form-item">
      {{ t('kernel.dns.rules.type') }}
      <Select v-model="fields.type" :options="DnsRuleTypeOptions" @change="updateRuleType" />
    </div>
    <Button
      v-if="fields.type !== RuleType.Inline || fields.payload.trim() === '{}'"
      data-testid="start-logical"
      size="small"
      @click="combine"
      >{{ t('logicalRules.title') }}</Button
    >
    <div class="form-item">
      {{ t('kernel.dns.rules.action') }}
      <Radio v-model="fields.action" :options="DnsRuleActionOptions" @change="updateRuleAction" />
    </div>
    <LogicalRuleEditor
      v-if="fields.type === RuleType.Inline"
      :key="editorKey"
      ref="editor"
      :context="logicalContext"
      :rule="fields"
      :outbounds="outboundOptions"
      :servers="serversOptions"
    />
    <div v-else-if="fields.type !== RuleType.RuleSet" class="form-item">
      {{ t('kernel.dns.rules.payload') }}
      <Radio
        v-if="fields.type === RuleType.ClashMode"
        v-model="fields.payload"
        :options="[
          {
            label: 'kernel.global',
            value: ClashMode.Global,
          },
          {
            label: 'kernel.direct',
            value: ClashMode.Direct,
          },
        ]"
      />
      <Select
        v-else-if="fields.type === RuleType.Inbound"
        v-model="fields.payload"
        :options="inboundOptions"
      />
      <Switch
        v-else-if="[RuleType.IpIsPrivate, RuleType.IpAcceptAny].includes(fields.type as any)"
        :model-value="fields.payload === 'true'"
        @change="(val) => (fields.payload = val ? 'true' : 'false')"
      />
      <Input v-else v-model="fields.payload" autofocus />
    </div>
    <div class="form-item">
      {{ t(fields.type === RuleType.Inline ? 'logicalRules.invert' : 'kernel.route.rules.invert') }}
      <Switch v-model="fields.invert" />
    </div>
    <Card class="mt-4 mb-16">
      <template v-if="fields.action === RuleAction.Route">
        <div class="form-item">
          {{ t('kernel.dns.rules.server') }}
          <Select v-model="fields.server" :options="serversOptions" />
        </div>
        <div class="form-item">
          {{ t('kernel.route.rules.strategy') }}
          <Select v-model="fields.strategy" :options="DomainStrategyOptions" />
        </div>
      </template>
      <template v-else-if="fields.action === RuleAction.RouteOptions">
        <div class="form-item">
          {{ t('kernel.route.rules.routeOptions') }}
          <CodeEditor v-model="fields.server" editable lang="json" class="w-full" />
        </div>
      </template>
      <template v-else-if="fields.action === RuleAction.Reject">
        <div class="form-item">
          {{ t('kernel.route.rules.action.rejectMethod') }}
          <Radio v-model="fields.server" :options="DnsRuleActionRejectOptions" />
        </div>
      </template>
      <template v-else-if="fields.action === RuleAction.Predefined">
        <div class="form-item">
          {{ t('kernel.route.rules.action.predefined') }}
          <CodeEditor v-model="fields.server" editable lang="json" class="w-full" />
        </div>
      </template>
      <template v-if="[RuleAction.Route, RuleAction.RouteOptions].includes(fields.action as any)">
        <div class="form-item">
          {{ t('kernel.route.rules.disable_cache') }}
          <Switch v-model="fields.disable_cache" />
        </div>
        <div class="form-item">
          {{ t('kernel.route.rules.client_subnet') }}
          <Input v-model="fields.client_subnet" editable />
        </div>
      </template>
    </Card>
    <template v-if="fields.type === RuleType.RuleSet">
      <Divider>{{ t('kernel.route.tab.rule_set') }}</Divider>
      <Empty v-if="ruleSet.length === 0" :description="t('kernel.route.rule_set.empty')" />
      <div v-else class="responsive-card-grid">
        <Card
          v-for="ruleset in ruleSet"
          :key="ruleset.tag"
          v-tips="ruleset.type"
          :title="ruleset.tag"
          :selected="isRulesetSelected(ruleset.id)"
          interactive
          class="text-12"
          @click="handleUse(ruleset)"
        >
          <div class="text-muted line-clamp-1">
            {{ ruleset.type }}
            {{ ruleset.type === RulesetType.Inline ? RulesetFormat.Source : ruleset.format }}
          </div>
        </Card>
      </div>
    </template>
  </Modal>
</template>

<style lang="less" scoped>
.warn {
  color: rgb(200, 193, 11);
}

.rule-content {
  min-width: 0;
  word-break: break-all;
}
</style>
