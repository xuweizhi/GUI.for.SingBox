<script setup lang="ts">
import { ref, computed, onMounted, onUnmounted, nextTick, useTemplateRef, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter, onBeforeRouteLeave, onBeforeRouteUpdate } from 'vue-router'

import { RuleAction, RuleType } from '@/enums/kernel'
import { useAppSettingsStore, useNodeGroupsStore, useProfilesStore } from '@/stores'
import {
  previewCode,
  confirm,
  deepClone,
  findOutboundGraphIssues,
  generateConfig,
  getOutboundChainLabels,
  getPrimaryProxyOutbound,
  isValidJson,
  message,
} from '@/utils'
import { EditConflict } from '@/utils/mergeEdits'
import { nativeOutbounds, profileIssues } from '@/utils/profileReferences'
import { inspectRulesets, type RulesetReference } from '@/utils/rulesetReferences'

interface Props {
  id?: string
  step?: number
}

enum Step {
  Name = 0,
  General = 1,
  Inbounds = 2,
  Outbounds = 3,
  Route = 4,
  Dns = 5,
  MixinScript = 6,
}

const props = withDefaults(defineProps<Props>(), {
  id: '',
  step: Step.General,
})

import DnsConfig from './DnsConfig.vue'
import GeneralConfig from './GeneralConfig.vue'
import InboundsConfig from './InboundsConfig.vue'
import MixinAndScript from './MixinAndScriptConfig.vue'
import OutboundsConfig from './OutboundsConfig.vue'
import RouteConfig from './RouteConfig.vue'
import SimpleProfileEditor from './SimpleProfileEditor.vue'

const { t } = useI18n()
const router = useRouter()
const route = useRoute()
const appSettingsStore = useAppSettingsStore()
const outboundEditor = useTemplateRef('outboundEditor')
const hasExplicitStep = Boolean(route.query.step || route.query.outbound)
const editorMode = ref<'simple' | 'advanced'>(
  hasExplicitStep
    ? 'advanced'
    : !props.id
      ? 'simple'
      : appSettingsStore.app.profileEditorMode || 'simple',
)
const setEditorMode = (mode: 'simple' | 'advanced') => {
  editorMode.value = mode
  appSettingsStore.app.profileEditorMode = mode
}
const openAdvancedStep = (step: number) => {
  setEditorMode('advanced')
  selectStep(step)
}
const editOutbound = async (id: string) => {
  editorMode.value = 'advanced'
  currentStep.value = Step.Outbounds
  await nextTick()
  outboundEditor.value?.editById(id)
}
onMounted(() => {
  if (typeof route.query.outbound === 'string') {
    const targetId = route.query.outbound
    const nextQuery = { ...route.query }
    delete nextQuery.outbound
    void router.replace({ query: nextQuery }).catch(() => undefined)
    void editOutbound(targetId)
  }
})
const profilesStore = useProfilesStore()
const nodeGroupsStore = useNodeGroupsStore()

const loading = ref(false)
const currentStep = ref(Math.max(1, Math.min(Step.MixinScript, props.step)))

watch(
  () => [props.step, route.query.step] as const,
  ([step, query]) => {
    if (query != null) editorMode.value = 'advanced'
    currentStep.value = step
  },
)

const selectStep = (step: number) => {
  const next = Math.max(1, Math.min(Step.MixinScript, step))
  currentStep.value = next
  if (String(route.query.step || '') !== String(next)) {
    void router.replace({ query: { ...route.query, step: String(next) } }).catch(() => undefined)
  }
}

const stepItems = [
  { title: 'profile.step.general' },
  { title: 'profile.step.inbounds' },
  { title: 'profile.step.outbounds' },
  { title: 'profile.step.route' },
  { title: 'profile.step.dns' },
  { title: 'profile.step.mixin-script' },
] as const

const profile = ref<App.Profile>(profilesStore.getProfileTemplate())

const primaryProxy = computed({
  get: () => getPrimaryProxyOutbound(profile.value)?.id || '',
  set: (id) => {
    profile.value.primary_proxy_outbound = id
  },
})

const inboundOptions = computed(() =>
  profile.value.inbounds.map((v) => ({ label: v.tag, value: v.id })),
)

const outboundOptions = computed(() => [
  ...profile.value.outbounds.map((v) => ({ label: v.tag, value: v.id })),
  ...nativeOutbounds(profile.value.native).map((v) => ({ label: v.tag, value: v.tag })),
])

const serverOptions = computed(() =>
  profile.value.dns.servers.map((v) => ({ label: v.tag, value: v.id })),
)

const generalConfig = computed({
  get() {
    return { log: profile.value.log, experimental: profile.value.experimental }
  },
  set({ log, experimental }) {
    profile.value.log = log
    profile.value.experimental = experimental
  },
})

const mixinAndScriptConfig = computed({
  get() {
    return { mixin: profile.value.mixin, script: profile.value.script }
  },
  set({ mixin, script }) {
    profile.value.mixin = mixin
    profile.value.script = script
  },
})

const nameRequired = ref(false)
const graphIssues = computed(() =>
  findOutboundGraphIssues(profile.value.outbounds, nodeGroupsStore.nodeGroups),
)
const referenceIssues = computed(() =>
  profileIssues(profile.value, profilesStore.mayProvideRulesets?.()),
)
const rulesetProblems = computed(
  () => inspectRulesets(profile.value, profilesStore.mayProvideRulesets?.()).problems,
)
const routeEditor = useTemplateRef('routeEditor')
const dnsEditor = useTemplateRef('dnsEditor')
const inboundEditor = useTemplateRef('inboundEditor')
const locateRule = async (item: Pick<RulesetReference, 'section' | 'ruleId'>) => {
  if (item.section === 'inbounds') {
    openAdvancedStep(Step.Inbounds)
    await nextTick()
    await inboundEditor.value?.showInbound(item.ruleId)
    return
  }
  openAdvancedStep(item.section === 'route' ? Step.Route : Step.Dns)
  await nextTick()
  if (!item.ruleId) routeEditor.value?.showRulesets()
  else await (item.section === 'route' ? routeEditor : dnsEditor).value?.editRule(item.ruleId)
}
const issueStep = {
  general: Step.General,
  inbounds: Step.Inbounds,
  outbounds: Step.Outbounds,
  route: Step.Route,
  dns: Step.Dns,
}
const validationReport = computed(() => {
  const p = profile.value
  const nameMissing = p.name.trim() ? 0 : 1
  const outboundCount = graphIssues.value.length
  const rulesetIds = new Set(p.route.rule_set.map((ruleset) => ruleset.id))
  const inboundIds = new Set(p.inbounds.map((inbound) => inbound.id))
  let routeCount = 0
  let dnsCount = 0
  const routeRuleLost = (rule: App.Rule) => {
    if (rule.type === RuleType.InsertionPoint) return false
    let lost = !rule.payload
    if (rule.action === RuleAction.Route) lost ||= !rule.outbound
    else if (rule.action === RuleAction.RouteOptions) lost ||= !isValidJson(rule.outbound)
    if (rule.type === RuleType.Inbound) lost ||= !inboundIds.has(rule.payload)
    else if (rule.type === RuleType.IpIsPrivate) lost ||= !['true', 'false'].includes(rule.payload)
    else if (rule.type === RuleType.RuleSet)
      lost ||= rule.payload.split(',').some((id) => !rulesetIds.has(id))
    return lost
  }
  const dnsRuleLost = (rule: App.DnsRule) => {
    if (rule.type === RuleType.InsertionPoint) return false
    let lost = !rule.payload
    if (rule.action === RuleAction.Route) lost ||= !rule.server
    else if (rule.action === RuleAction.RouteOptions || rule.action === RuleAction.Predefined)
      lost ||= !isValidJson(rule.server)
    else if (rule.action === RuleAction.Reject) lost ||= !['default', 'drop'].includes(rule.server)
    if (rule.type === RuleType.Inbound) lost ||= !inboundIds.has(rule.payload)
    else if (rule.type === RuleType.RuleSet)
      lost ||= rule.payload.split(',').some((id) => !rulesetIds.has(id))
    else if (rule.type === RuleType.Inline) lost ||= !isValidJson(rule.payload)
    return lost
  }
  routeCount += p.route.rules.filter((rule) => rule.enable && routeRuleLost(rule)).length
  dnsCount += p.dns.rules.filter((rule) => rule.enable && dnsRuleLost(rule)).length
  const stepIssues = [0, 0, outboundCount, routeCount, dnsCount, 0]
  for (const issue of referenceIssues.value) {
    const index = issueStep[issue.section] - 1
    stepIssues[index] = (stepIssues[index] || 0) + 1
  }
  const total = nameMissing + stepIssues.reduce((sum, count) => sum + count, 0)
  return { nameMissing, stepIssues, total }
})
const validationIssueCount = computed(() => validationReport.value.total)
const firstIssueStep = computed(() =>
  validationReport.value.stepIssues.findIndex((count) => count > 0),
)
const firstIssueLabel = computed(() =>
  t(
    validationReport.value.nameMissing
      ? 'profile.name'
      : stepItems[firstIssueStep.value]?.title || 'router.profiles',
  ),
)
const jumpToFirstIssue = () => {
  if (validationReport.value.nameMissing) {
    nameRequired.value = true
    document.getElementById('profile-name')?.focus()
    return
  }
  const idx = firstIssueStep.value
  if (idx !== -1) {
    setEditorMode('advanced')
    selectStep(idx + 1)
  }
}
const counts = computed(() => [
  null,
  profile.value.inbounds.length,
  profile.value.outbounds.length,
  profile.value.route.rules.length,
  profile.value.dns.servers.length + profile.value.dns.rules.length,
  null,
])
const handleSave = async () => {
  if (loading.value || missing) return
  if (!profile.value.name.trim()) {
    nameRequired.value = true
    document.getElementById('profile-name')?.focus()
    return
  }
  if (graphIssues.value.some((issue) => issue.type === 'reserved-tag')) {
    openAdvancedStep(Step.Outbounds)
    message.error(t('kernel.outbounds.reservedTag'))
    return
  }
  const cycle = graphIssues.value.find((issue) => issue.type === 'cycle')
  if (cycle) {
    openAdvancedStep(Step.Outbounds)
    message.error(
      t('kernel.outbounds.cycle', [
        getOutboundChainLabels(cycle.chain, profile.value.outbounds).join(' → '),
      ]),
    )
    return
  }
  const missingNodeGroup = graphIssues.value.find((issue) => issue.type === 'missing-node-group')
  if (missingNodeGroup) {
    openAdvancedStep(Step.Outbounds)
    message.error(t('kernel.outbounds.missingNodeGroup', [missingNodeGroup.targetId]))
    return
  }
  const issue = referenceIssues.value[0]
  if (issue) {
    const location = rulesetProblems.value.find((i) => i.path === issue.path)
    if (location) await locateRule(location)
    else openAdvancedStep(issueStep[issue.section])
    message.error(t(`profileSimple.${issue.reason}`, [issue.value, issue.path]))
    return
  }
  const primaryProxy = getPrimaryProxyOutbound(profile.value)
  profile.value.primary_proxy_outbound = primaryProxy?.id

  loading.value = true
  try {
    if (props.id) {
      await profilesStore.editProfile(props.id, profile.value, JSON.parse(baseline))
    } else {
      await profilesStore.addProfile(profile.value)
    }
    baseline = JSON.stringify(profile.value)
    message.success('common.success')
    await router.push('/profiles')
  } catch (error: any) {
    console.error('handleSave: ', error)
    message.error(error instanceof EditConflict ? t('common.editConflict') : error)
  } finally {
    loading.value = false
  }
}

const handlePreview = async () => {
  try {
    const config = await generateConfig(profile.value)
    previewCode(profile.value.name || t('common.preview'), JSON.stringify(config, null, 2))
  } catch (error: any) {
    message.error(error.message || error)
  }
}

const original = props.id ? profilesStore.getProfileById(props.id) : undefined
const missing = Boolean(props.id && !original)
if (original) profile.value = deepClone(original)
let baseline = JSON.stringify(profile.value)
const dirty = () => JSON.stringify(profile.value) !== baseline
const allowLeave = async () => {
  if (!dirty()) return true
  try {
    await confirm(t('common.warning'), t('workspace.discard'))
    return true
  } catch {
    return false
  }
}
onBeforeRouteLeave(allowLeave)
onBeforeRouteUpdate((to, from) => {
  if (to.path === from.path) return true
  return allowLeave()
})
const beforeUnload = (event: BeforeUnloadEvent) => {
  if (dirty()) {
    event.preventDefault()
    event.returnValue = ''
  }
}
onMounted(() => window.addEventListener('beforeunload', beforeUnload))
onUnmounted(() => window.removeEventListener('beforeunload', beforeUnload))
</script>

<template>
  <Empty v-if="missing" description="workspace.missingProfile" />
  <section v-else class="profile-workspace" :class="{ 'is-simple': editorMode === 'simple' }">
    <header class="profile-header flex flex-wrap items-center gap-8">
      <RouterLink to="/profiles">← {{ t('router.profiles') }}</RouterLink>
      <Input
        v-model="profile.name"
        input-id="profile-name"
        :label="t('profile.name')"
        :placeholder="t('profile.name')"
        class="flex-1 min-w-128"
      />
      <Radio
        :model-value="editorMode"
        :options="[
          { label: 'profileSimple.modeSimple', value: 'simple' },
          { label: 'profileSimple.modeAdvanced', value: 'advanced' },
        ]"
        size="small"
        data-testid="profile-editor-mode"
        @change="(value: string) => setEditorMode(value as 'simple' | 'advanced')"
      />
      <Button icon="preview" @click="handlePreview">{{ t('common.preview') }}</Button>
      <Button @click="router.push('/profiles')">{{ t('common.cancel') }}</Button>
      <Button type="primary" :loading="loading" @click="handleSave">{{ t('common.save') }}</Button>
      <small v-if="nameRequired && !profile.name.trim()" class="field-error" role="alert"
        >{{ t('profile.name') }} · {{ t('workspace.required') }}</small
      >
    </header>
    <nav
      v-if="editorMode === 'advanced'"
      class="profile-stepper"
      :aria-label="t('router.profiles')"
    >
      <Button
        v-for="(item, index) in stepItems"
        :key="item.title"
        :type="index + 1 === currentStep ? 'link' : 'text'"
        :aria-current="index + 1 === currentStep ? 'page' : undefined"
        class="justify-start shrink-0"
        @click="selectStep(index + 1)"
      >
        <span>{{ t(item.title) }}</span>
        <span v-if="counts[index] != null" class="ml-4 text-12 text-secondary">{{
          counts[index]
        }}</span>
        <span v-if="validationReport.stepIssues[index]" class="step-issue-badge ml-auto text-12">{{
          validationReport.stepIssues[index]
        }}</span>
      </Button>
      <button
        v-for="issue in rulesetProblems"
        :key="issue.path"
        type="button"
        class="profile-health text-12"
        @click="locateRule(issue)"
      >
        {{
          issue.deferred
            ? t('profileSimple.rulesetDeferred', [issue.path])
            : t('profileSimple.' + issue.reason, [issue.value, issue.path])
        }}
        {{ issue.active ? '' : t('common.disabled') }}
      </button>
      <button
        v-if="validationIssueCount"
        type="button"
        class="profile-health profile-health--issue text-12 text-danger"
        role="status"
        @click="jumpToFirstIssue"
      >
        {{ t('workspace.reviewSection', [firstIssueLabel]) }} · {{ validationIssueCount }}
      </button>
      <span v-else class="profile-health profile-health--ok text-12" role="status">{{
        t('workspace.validationOk')
      }}</span>
    </nav>
    <main class="profile-content">
      <SimpleProfileEditor
        v-if="editorMode === 'simple'"
        v-model="profile"
        @open-advanced-step="openAdvancedStep"
      />
      <template v-else>
        <div v-show="currentStep === Step.General">
          <GeneralConfig v-model="generalConfig" :outbound-options="outboundOptions" />
        </div>
        <div v-show="currentStep === Step.Inbounds">
          <InboundsConfig
            ref="inboundEditor"
            v-model="profile.inbounds"
            :profile="profile"
            @locate="(ruleId: string) => locateRule({ section: 'route', ruleId })"
          />
        </div>
        <div v-show="currentStep === Step.Outbounds">
          <OutboundsConfig ref="outboundEditor" v-model="profile.outbounds" :profile="profile" />
        </div>
        <div v-show="currentStep === Step.Route">
          <RouteConfig
            ref="routeEditor"
            v-model="profile.route"
            v-model:outbounds="profile.outbounds"
            v-model:primary-proxy-outbound="primaryProxy"
            :inbound-options="inboundOptions"
            :outbound-options="outboundOptions"
            :server-options="serverOptions"
            :dns="profile.dns"
            :inbounds="profile.inbounds"
            :experimental="profile.experimental"
            @locate="locateRule"
            @edit-outbound="editOutbound"
          />
        </div>
        <div v-show="currentStep === Step.Dns">
          <DnsConfig
            ref="dnsEditor"
            v-model="profile.dns"
            :profile="profile"
            :inbound-options="inboundOptions"
            :outbound-options="outboundOptions"
            :rule-set="profile.route.rule_set"
          />
        </div>
        <div v-show="currentStep === Step.MixinScript">
          <MixinAndScript v-model="mixinAndScriptConfig" />
        </div>
      </template>
    </main>
  </section>
</template>
<style scoped>
.profile-workspace {
  display: grid;
  grid-template: auto minmax(0, 1fr) / minmax(150px, 190px) minmax(0, 1fr);
  gap: 16px;
  height: 100%;
  min-height: 0;
}
.profile-workspace.is-simple {
  grid-template-columns: minmax(0, 1fr);
}
.profile-header {
  grid-column: 1/-1;
  padding-bottom: 12px;
  border-bottom: 1px solid var(--surface-border);
}
.profile-stepper {
  display: flex;
  flex-direction: column;
  align-items: stretch;
  gap: 4px;
  min-height: 0;
  overflow-y: auto;
}
.step-issue-badge {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  min-width: 18px;
  padding: 0 5px;
  border-radius: 999px;
  font-weight: 700;
  color: var(--danger-color);
  background: var(--danger-soft);
}
.profile-health {
  margin-top: 8px;
  padding: 5px 10px;
  border: 0;
  border-radius: 999px;
  font-weight: 600;
  text-align: left;
}
.profile-health--ok {
  color: var(--color-success);
  background: var(--success-soft);
}
.profile-health--issue {
  background: var(--danger-soft);
  cursor: pointer;
}
.profile-content {
  min-width: 0;
  overflow: auto;
}
@container (max-width: 640px) {
  .profile-workspace {
    grid-template: auto auto minmax(0, 1fr) / minmax(0, 1fr);
    gap: 8px;
  }
  .profile-header {
    display: grid;
    grid-template-columns: repeat(3, minmax(0, 1fr));
  }
  .profile-header > a {
    grid-column: 1 / -1;
  }
  .profile-header > .gui-input {
    grid-column: 1 / -1;
    width: 100%;
  }
  .profile-header > .gui-button {
    min-width: 0;
  }
  .profile-header > .field-error {
    grid-column: 1 / -1;
  }
  .profile-stepper {
    flex-direction: row;
    align-items: center;
    overflow-x: auto;
    overflow-y: hidden;
  }
  .profile-health {
    margin-top: 0;
    margin-left: auto;
    white-space: nowrap;
    flex-shrink: 0;
  }
}
</style>
