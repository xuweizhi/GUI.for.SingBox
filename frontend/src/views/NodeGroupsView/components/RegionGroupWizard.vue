<script setup lang="ts">
import { computed, h, inject, ref, shallowRef, toRaw } from 'vue'
import { useI18n } from 'vue-i18n'

import { NodeGroupsFilePath, SubscribesFilePath } from '@/constant/app'
import { useNodeGroupsStore, useSubscribesStore } from '@/stores'
import { useResourceVersions } from '@/stores/resourceVersions'
import { withConfigMutation } from '@/utils/configPersistence'
import { message } from '@/utils/interaction'
import { previewRegions, regionDraft } from '@/utils/regionGroups'

import Button from '@/components/Button/index.vue'

const { t } = useI18n()
const groups = useNodeGroupsStore()
const sources = useSubscribesStore()
const resources = useResourceVersions()
const close = inject<() => void>('submit')!
const all = ref(true)
const selected = ref<string[]>([])
const enabled = computed(() => sources.subscribes.filter((sub) => !sub.disabled))
const included = computed(() =>
  all.value ? null : enabled.value.filter((s) => selected.value.includes(s.id)).map((s) => s.id),
)
// The preview belongs to the reviewed revisions. Avoid tracking every node in
// every preset as a reactive dependency while the user selects sources.
const preview = shallowRef<ReturnType<typeof previewRegions>>()
const choices = ref<Record<string, { checked: boolean; name: string; excluded: Set<string> }>>({})
const step = ref(1)
const busy = ref(false)
const stale = ref(false)
const saved = ref(false)
const error = ref('')
const revision = () => ({
  groups: resources.versions[NodeGroupsFilePath]!,
  subscriptions: resources.versions[SubscribesFilePath]!,
})
const reviewed = ref(revision())

function goBack() {
  step.value--
  error.value = ''
}
function showPreview() {
  preview.value = previewRegions(
    toRaw(sources.subscribes),
    included.value,
    toRaw(groups.nodeGroups),
  )
  const next: typeof choices.value = {}
  for (const row of preview.value.rows) {
    const previous = choices.value[row.code]
    next[row.code] = {
      checked: !row.existing.length && (previous?.checked ?? true),
      name: previous?.name ?? t('regions.names.' + row.code),
      excluded: previous?.excluded ?? new Set(),
    }
  }
  choices.value = next
  reviewed.value = revision()
  step.value = 2
}
const outdated = computed(() => {
  const current = revision()
  return (
    !saved.value &&
    step.value > 1 &&
    (reviewed.value.groups !== current.groups ||
      reviewed.value.subscriptions !== current.subscriptions)
  )
})
const rows = computed(() =>
  (preview.value?.rows ?? []).flatMap((row) => {
    const choice = choices.value[row.code]
    if (!choice) return []
    const nodes = row.nodes.filter((n) => !choice.excluded.has(n.key))
    return [{ ...row, choice, visibleNodes: nodes, count: nodes.length }]
  }),
)
const selectedRows = computed(() => rows.value.filter((r) => r.choice.checked))
const conflicts = computed(() => {
  const names = new Set(groups.nodeGroups.map((g) => g.name.trim()))
  const invalid = new Set<string>()
  for (const row of selectedRows.value) {
    const name = row.choice.name.trim()
    if (!name || names.has(name) || !row.count) invalid.add(row.code)
    names.add(name)
  }
  return invalid
})
const conflictLimit = ref(30)
async function refresh() {
  busy.value = true
  error.value = ''
  try {
    await sources.reloadFromDisk()
    await withConfigMutation(groups.setupNodeGroups)
    showPreview()
    stale.value = false
  } catch {
    error.value = t('regions.failure')
  } finally {
    busy.value = false
  }
}
async function advance() {
  if (busy.value) return
  error.value = ''
  if (step.value === 1) return showPreview()
  if (outdated.value || stale.value) return refresh()
  if (!selectedRows.value.length || conflicts.value.size) return
  if (step.value === 2) {
    step.value = 3
    return
  }
  const drafts = selectedRows.value.map((row) =>
    regionDraft(row, row.choice.name, row.choice.excluded),
  )
  const copies = drafts.filter((_, i) => selectedRows.value[i]!.existing.length).map((d) => d.id)
  busy.value = true
  try {
    await groups.addNodeGroups(drafts, reviewed.value, copies)
    saved.value = true
    message.success(t('regions.created', [drafts.length]))
    close()
  } catch (cause) {
    stale.value = /stale|changed since|duplicate/i.test(String(cause))
    error.value = t(stale.value ? 'regions.stale' : 'regions.failure')
  } finally {
    busy.value = false
  }
}
const canProceed = computed(() =>
  step.value === 1
    ? !!(included.value ?? enabled.value).length
    : stale.value || outdated.value || (selectedRows.value.length > 0 && !conflicts.value.size),
)
const modalSlots = {
  submit: () =>
    h(
      Button,
      { type: 'primary', disabled: !canProceed.value, loading: busy.value, onClick: advance },
      () =>
        t(
          step.value === 1
            ? 'regions.preview'
            : stale.value || outdated.value
              ? 'regions.reload'
              : step.value === 2
                ? 'regions.review'
                : 'regions.create',
          [selectedRows.value.length],
        ),
    ),
}
defineExpose({ modalSlots })
</script>

<template>
  <div class="region-wizard flex flex-col gap-12">
    <div class="flex flex-wrap items-center gap-8">
      <Button v-if="step > 1" size="small" :disabled="busy" @click="goBack">{{
        t('regions.back')
      }}</Button>
      <strong
        >{{ step }} / 3　{{
          t(['regions.sources', 'regions.preview', 'regions.review'][step - 1]!)
        }}</strong
      >
    </div>
    <p v-if="error || outdated" class="field-error" role="alert">
      {{ error || t('regions.stale') }}
    </p>
    <template v-if="step === 1">
      <p class="text-secondary">{{ t('regions.hint') }}</p>
      <label><input v-model="all" type="checkbox" />{{ t('regions.all') }}</label>
      <div v-if="!all" class="regions-grid">
        <label v-for="sub in enabled" :key="sub.id" class="surface-inset p-8">
          <input v-model="selected" type="checkbox" :value="sub.id" />{{ sub.name }} ({{
            sub.proxies.length
          }})
        </label>
      </div>
      <Empty v-if="!enabled.length" description="regions.noSource" />
    </template>
    <template v-else-if="step === 2 && preview">
      <p class="text-secondary">
        {{ t('regions.summary', [preview.total, preview.matched, preview.conflicts.length]) }}
      </p>
      <details v-if="preview.conflicts.length" class="surface-inset p-8">
        <summary>{{ t('regions.conflicts', [preview.conflicts.length]) }}</summary>
        <div
          v-for="{ node, codes } in preview.conflicts.slice(0, conflictLimit)"
          :key="node.key"
          class="flex flex-wrap items-center gap-8 pt-8"
        >
          <span>{{ node.subscription.name }} / {{ node.proxy.tag }}</span>
          <label v-for="code in codes" :key="code">
            <input
              v-if="choices[code]"
              v-model="choices[code]!.excluded"
              type="checkbox"
              :value="node.key"
            />
            {{ t('regions.exclude', [code]) }}
          </label>
        </div>
        <Button
          v-if="preview.conflicts.length > conflictLimit"
          size="small"
          @click="conflictLimit += 30"
          >{{ t('common.more') }}</Button
        >
      </details>
      <div class="regions-grid">
        <section v-for="row in rows" :key="row.code" class="surface-inset p-12 flex flex-col gap-8">
          <label
            ><input v-model="row.choice.checked" type="checkbox" />
            <strong>{{ row.flag }} {{ row.code }} · {{ row.count }}</strong>
            {{ row.existing.length ? t('regions.copy') : t('regions.names.' + row.code) }}
          </label>
          <small v-if="row.existing.length">{{
            t('regions.existing', [row.existing.map((g) => g.name).join('、')])
          }}</small>
          <Input
            v-if="row.choice.checked"
            v-model="row.choice.name"
            :label="t('nodeGroups.name')"
            size="small"
            :max-width="false"
          />
          <small v-if="conflicts.has(row.code)" role="alert" class="field-error">{{
            t(row.count ? 'regions.duplicate' : 'regions.empty')
          }}</small>
          <small class="text-muted">{{
            row.visibleNodes
              .slice(0, 3)
              .map((n) => n.proxy.tag)
              .join(' · ')
          }}</small>
        </section>
      </div>
      <details v-for="key in ['unmatched', 'notices'] as const" :key="key">
        <summary>{{ t('regions.' + key) }} ({{ preview[key].length }})</summary>
        <p class="text-secondary">
          {{ preview[key].map((n) => n.subscription.name + ' / ' + n.proxy.tag).join(' · ') }}
        </p>
      </details>
    </template>
    <template v-else>
      <p>{{ t('regions.confirm', [selectedRows.length]) }}</p>
      <div v-for="row in selectedRows" :key="row.code" class="surface-inset p-8">
        {{ row.flag }} {{ row.choice.name }} · {{ t('nodeGroups.resolved') }} {{ row.count }}
      </div>
    </template>
  </div>
</template>
<style scoped>
.region-wizard {
  overflow-wrap: anywhere;
}
.regions-grid {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(min(100%, 230px), 1fr));
  gap: 10px;
}
.regions-grid > * {
  min-width: 0;
}
label,
summary {
  cursor: pointer;
}
label {
  display: flex;
  align-items: center;
  gap: 8px;
  min-height: 30px;
}
input[type='checkbox'] {
  appearance: auto;
  width: 16px;
  height: 16px;
  flex: none;
  accent-color: var(--primary-color);
}
</style>
