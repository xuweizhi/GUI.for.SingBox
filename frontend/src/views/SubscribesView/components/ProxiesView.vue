<script setup lang="ts">
import { ref, computed, inject, h } from 'vue'
import { VueDraggable } from 'vue-draggable-plus'
import { useI18n } from 'vue-i18n'

import { ClipboardSetText } from '@/bridge'
import { DraggableOptions } from '@/constant/app'
import { useBool } from '@/hooks'
import { useFormDraft } from '@/hooks/useFormDraft'
import { useNodeGroupsStore, useSubscribesStore } from '@/stores'
import { nodeEditorReader, type EditorSnapshot } from '@/stores/resourceVersions'
import {
  buildSingBoxOutbound,
  buildSmartRegExp,
  deepClone,
  DefaultCustomNodeDraft,
  message,
  modal,
  outboundToCustomNodeDraft,
  sampleID,
  type CustomNodeDraft,
} from '@/utils'
import { shareNode, type ShareResult } from '@/utils/nodeShare'
import {
  duplicateNodeTag,
  extractSubscriptionConfig,
  nodeReferences,
  renameSubscriptionReferences,
  isSubscriptionEndpoint,
  validateSubscriptionEntries,
} from '@/utils/subscriptionConfig'

import Button from '@/components/Button/index.vue'

import CustomNodeEditor from './CustomNodeEditor.vue'
import NodeShareDialog from './NodeShareDialog.vue'

interface Props {
  initialNodeId?: string
  initialTag?: string
  sub: App.Subscription
}

const props = defineProps<Props>()

const editId = ref('')
const isEdit = ref(false)
const editMode = ref<'form' | 'json'>('json')
const nodeDraft = ref<CustomNodeDraft>(DefaultCustomNodeDraft('socks'))
const nodeErrorField = ref('')
const nodeErrorMessage = ref('')
const loading = ref(false)
const keywords = ref(props.initialTag || '')
const locating = ref(!!props.initialTag || !!props.initialNodeId)
const proxyType = ref('')
const details = ref()
const allFieldsProxies = ref<any[]>([])
const sub = ref(deepClone(props.sub))

const [showDetails, toggleDetails] = useBool(false)

const filteredProxyTypeOptions = computed(() => {
  const proxyProtocols = sub.value.proxies.reduce((p, c) => {
    p[c.type] = (p[c.type] || 0) + 1
    return p
  }, {} as Recordable)
  return [{ label: 'workspace.all', value: '', count: 0 }].concat(
    Object.entries(proxyProtocols).map(([label, count]) => ({
      label: `${label}(${count})`,
      value: label,
      count,
    })),
  )
})

const filteredProxies = computed(() => {
  const q = keywords.value.trim()
  const matcher = q && !locating.value ? buildSmartRegExp(q, 'i') : null
  return sub.value.proxies.filter((v) => {
    const hitType = proxyType.value ? proxyType.value === v.type : true
    const hitName = locating.value
      ? props.initialNodeId
        ? props.initialNodeId === v.id
        : props.initialTag === v.tag
      : matcher
        ? matcher.test(v.tag)
        : true
    return hitName && hitType
  })
})

const handleInspectProxy = async (record: App.Subscription['proxies'][0], edit = false) => {
  try {
    const proxy = await getProxyByTag(record.tag)
    details.value = JSON.stringify(proxy, null, 2)
    const parsedDraft = outboundToCustomNodeDraft(proxy)
    nodeDraft.value = parsedDraft || DefaultCustomNodeDraft('socks')
    editMode.value = edit && parsedDraft ? 'form' : 'json'
    nodeErrorField.value = ''
    nodeErrorMessage.value = ''
    isEdit.value = edit
    editId.value = edit ? record.tag : ''
    toggleDetails()
  } catch (error: any) {
    message.error(error)
  }
}

const handleCopyProxy = async (record: App.Subscription['proxies'][0]) => {
  try {
    const proxy = await getProxyByTag(record.tag)
    await ClipboardSetText(JSON.stringify(proxy, null, 2))
    message.success('common.copied')
  } catch (error: any) {
    message.error(error)
  }
}

const pendingAssignments = ref<{ groupId: string; nodeId: string }[]>([])

const handleDeleteProxy = async (record: App.Subscription['proxies'][number]) => {
  try {
    await initAllFieldsProxies()
    const refs = nodeReferences(allFieldsProxies.value, sub.value.importedDns?.servers).filter(
      (ref) => ref.tag === record.tag && ref.owner !== record.tag,
    )
    if (refs.length) {
      message.error(t('profileSimple.inUse', [record.tag, refs.map((ref) => ref.owner).join(', ')]))
      return
    }
    sub.value.proxies = sub.value.proxies.filter((node) => node.id !== record.id)
    allFieldsProxies.value = allFieldsProxies.value.filter((node) => node.tag !== record.tag)
    pendingAssignments.value = pendingAssignments.value.filter((item) => item.nodeId !== record.id)
  } catch (error) {
    message.error(error)
  }
}

const handleAddToManualGroup = (groupId: string, record: App.Subscription['proxies'][number]) => {
  if (
    pendingAssignments.value.some((item) => item.groupId === groupId && item.nodeId === record.id)
  )
    return
  pendingAssignments.value.push({ groupId, nodeId: record.id })
  message.info('nodeGroups.addOnSave')
}

const menus: App.Menu[] = [
  {
    label: 'common.details',
    handler: (record: App.Subscription['proxies'][0]) => handleInspectProxy(record, false),
  },
  {
    label: 'common.copy',
    handler: handleCopyProxy,
  },
  {
    label: 'common.edit',
    handler: (record: App.Subscription['proxies'][0]) => handleInspectProxy(record, true),
  },
  {
    label: 'common.delete',
    handler: handleDeleteProxy,
  },
]

const { t } = useI18n()
const subscribeStore = useSubscribesStore()
const nodeGroupsStore = useNodeGroupsStore()
const manualNodeGroups = computed(() =>
  nodeGroupsStore.nodeGroups.filter((group) => group.mode === 'manual'),
)

const generateMenus = (record: App.Subscription['proxies'][0]): App.Menu[] => [
  ...menus.map((item) => ({ ...item, handler: () => item.handler?.(record) })),
  { label: '', separator: true },
  {
    label: 'nodeGroups.addNode',
    children: manualNodeGroups.value.length
      ? manualNodeGroups.value.map((group) => ({
          label: group.name,
          handler: () => handleAddToManualGroup(group.id, record),
        }))
      : [{ label: 'nodeGroups.noManualGroups', disabled: true }],
  },
]

const handleCancel = inject('cancel') as any
const handleSubmit = inject('submit') as any
const { resetBaseline, isDirty } = useFormDraft(() => [
  sub.value.proxies,
  pendingAssignments.value,
  allFieldsProxies.value,
  sub.value.importedDns,
])

const handleSave = async () => {
  if (loading.value) return
  loading.value = true
  try {
    await initAllFieldsProxies()
    if (allFieldsProxies.value.length !== sub.value.proxies.length) {
      throw new Error(t('subscribe.ambiguousCache'))
    }
    const entries = new Map(allFieldsProxies.value.map((entry) => [entry.tag, entry]))
    const sorted = sub.value.proxies.map((proxy) => {
      const entry = entries.get(proxy.tag)
      if (!entry) throw new Error(`Missing node configuration: ${proxy.tag}`)
      return entry
    })
    await subscribeStore.editSubscribe(sub.value.id, sub.value, {
      snapshot,
      content: JSON.stringify(sorted, null, 2),
      assignments: pendingAssignments.value,
    })
    handleSubmit()
  } catch (error: any) {
    message.error(error)
  } finally {
    loading.value = false
  }
}

const handleAdd = async () => {
  editId.value = ''
  details.value = ''
  nodeDraft.value = DefaultCustomNodeDraft('socks')
  editMode.value = 'form'
  nodeErrorField.value = ''
  nodeErrorMessage.value = ''
  isEdit.value = true
  toggleDetails()
}

const handleSwitchEditMode = (nextMode: string) => {
  const mode = nextMode as 'form' | 'json'
  if (mode === editMode.value) return
  nodeErrorField.value = ''
  nodeErrorMessage.value = ''
  if (mode === 'json') {
    const built = buildSingBoxOutbound(nodeDraft.value)
    if (built.ok) details.value = JSON.stringify(built.outbound, null, 2)
    // An empty form can always start in JSON mode. Keep the original JSON
    // accessible when an imported node cannot be represented by this form.
    else if (nodeDraft.value.original) {
      nodeErrorField.value = built.field
      nodeErrorMessage.value = t(built.error)
      return
    }
  } else if (details.value?.trim()) {
    try {
      const parsed = JSON.parse(details.value)
      const converted = outboundToCustomNodeDraft(parsed)
      if (!converted) {
        message.warn(t('subscribe.customNode.unsupportedProtocol'))
        return
      }
      nodeDraft.value = converted
    } catch (error: any) {
      message.error(error.message || error)
      return
    }
  }
  editMode.value = mode
}

const onEditEnd = async () => {
  let proxy: any
  nodeErrorField.value = ''
  nodeErrorMessage.value = ''
  try {
    if (editMode.value === 'form') {
      const built = buildSingBoxOutbound(nodeDraft.value)
      if (!built.ok) {
        nodeErrorField.value = built.field
        nodeErrorMessage.value = t(built.error)
        return false
      }
      proxy = built.outbound
    } else {
      proxy = JSON.parse(details.value)
    }

    validateSubscriptionEntries([proxy])
    if (sub.value.proxies.some((node) => node.tag === proxy.tag && node.tag !== editId.value)) {
      if (editMode.value === 'form') {
        nodeErrorField.value = 'tag'
        nodeErrorMessage.value = t('subscribe.duplicateNodeTag', [proxy.tag])
      }
      throw new Error(t('subscribe.duplicateNodeTag', [proxy.tag]))
    }
    await initAllFieldsProxies()
    if (
      editId.value &&
      (!allFieldsProxies.value.some((node) => node.tag === editId.value) ||
        !sub.value.proxies.some((node) => node.tag === editId.value))
    ) {
      throw new Error(t('subscribe.ambiguousCache'))
    }
  } catch (error: any) {
    message.error(error.message || error)
    return false
  }

  const allFieldsProxiesIdx = allFieldsProxies.value.findIndex((v: any) => v.tag === editId.value)
  const subProxiesIdx = sub.value.proxies.findIndex((v) => v.tag === editId.value)

  if (allFieldsProxiesIdx !== -1 && subProxiesIdx !== -1) {
    allFieldsProxies.value.splice(allFieldsProxiesIdx, 1, proxy)
    if (proxy.tag !== editId.value) {
      renameSubscriptionReferences(
        allFieldsProxies.value,
        sub.value.importedDns?.servers,
        new Map([[editId.value, proxy.tag]]),
      )
    }
    sub.value.proxies.splice(subProxiesIdx, 1, {
      ...sub.value.proxies[subProxiesIdx]!,
      tag: proxy.tag,
      type: proxy.type,
      kind: isSubscriptionEndpoint(proxy) ? 'endpoint' : undefined,
    })
  } else {
    allFieldsProxies.value.push(proxy)
    sub.value.proxies.push({
      id: sampleID(),
      tag: proxy.tag,
      type: proxy.type,
      ...(isSubscriptionEndpoint(proxy) ? { kind: 'endpoint' as const } : {}),
    })
  }
}

const readContent = nodeEditorReader(sub.value)
let snapshot: EditorSnapshot
let loaded: Promise<void> | undefined
const initAllFieldsProxies = () => {
  loaded ??= (async () => {
    snapshot = await readContent()
    const content = snapshot.raw ?? '[]'
    const extracted = extractSubscriptionConfig(JSON.parse(content))
    if (duplicateNodeTag(extracted.outbounds) || duplicateNodeTag(sub.value.proxies)) {
      throw new Error(t('subscribe.ambiguousCache'))
    }
    const wasDirty = isDirty()
    allFieldsProxies.value = extracted.outbounds
    if (extracted.importedDns) sub.value.importedDns = extracted.importedDns
    if (!wasDirty) resetBaseline()
  })().catch((error) => {
    loaded = undefined
    throw error
  })
  return loaded
}

const getProxyByTag = async (tag: string) => {
  await initAllFieldsProxies()
  const proxy = allFieldsProxies.value.find((v: any) => v.tag === tag)
  if (!proxy) throw 'Proxy Not Found'
  return proxy
}

const chosen = ref<string[]>([])
async function openShare(ids: string[]) {
  try {
    await initAllFieldsProxies()
    const raw = new Map<string, Recordable | null>()
    for (const n of allFieldsProxies.value) raw.set(n.tag, raw.has(n.tag) ? null : n)
    const byID = new Map<string, App.Subscription['proxies'][number] | null>()
    const seenTags = new Set<string>()
    for (const n of sub.value.proxies) {
      byID.set(n.id, byID.has(n.id) ? null : n)
      if (seenTags.has(n.tag)) raw.set(n.tag, null)
      seenTags.add(n.tag)
    }
    const results = ids.map((id): ShareResult => {
      const meta = byID.get(id)
      const node = meta && raw.get(meta.tag)
      return node && node.type === meta.type && node._gui_kind === meta.kind
        ? shareNode(
            node,
            !!sub.value.importedDns?.servers.length || !!sub.value.outboundDns?.length,
          )
        : { reason: 'metadata' }
    })
    modal({
      title: 'share.title',
      submit: false,
      afterDestroy: () => {
        results.length = 0
      },
    })
      .setContent(NodeShareDialog, { results })
      .open()
  } catch {
    message.error('share.metadata')
  }
}

const modalSlots = {
  cancel: () =>
    h(
      Button,
      {
        disabled: loading.value,
        onClick: handleCancel,
      },
      () => t('common.cancel'),
    ),
  submit: () =>
    h(
      Button,
      {
        type: 'primary',
        loading: loading.value,
        onClick: handleSave,
      },
      () => t('common.save'),
    ),
}

defineExpose({ modalSlots })
</script>

<template>
  <div class="h-full flex flex-col">
    <div class="flex flex-wrap items-center gap-8">
      <span class="text-12 text-muted"> {{ t('subscribes.proxies.type') }}: </span>
      <Select v-model="proxyType" :options="filteredProxyTypeOptions" size="small" />
      <Input
        v-model="keywords"
        :placeholder="t('subscribes.proxies.name')"
        clearable
        size="small"
        class="flex-1 min-w-160"
        @update:model-value="locating = false"
      />
      <span class="resource-count-badge">
        {{
          keywords.trim() || proxyType
            ? `${filteredProxies.length} / ${sub.proxies.length}`
            : sub.proxies.length
        }}
      </span>
      <Button size="small" :disabled="!chosen.length" @click="openShare(chosen)"
        >{{ t('share.batch') }} ({{ chosen.length }})</Button
      >
      <Button type="primary" size="small" icon="add" @click="handleAdd">
        {{ t('subscribes.proxies.add') }}
      </Button>
    </div>

    <div
      v-if="filteredProxies.length === 0"
      class="flex-1 flex flex-col items-center justify-center gap-8"
    >
      <Empty />
      <Button
        v-if="keywords.trim() || proxyType"
        size="small"
        @click="
          () => {
            locating = false
            keywords = ''
            proxyType = ''
          }
        "
      >
        {{ t('workspace.clearFilters') }}
      </Button>
    </div>

    <VueDraggable
      v-else
      v-model="sub.proxies"
      v-bind="DraggableOptions"
      :disabled="Boolean(keywords.trim() || proxyType)"
      class="proxies-grid gap-8 mt-10 overflow-y-auto pb-8"
    >
      <Card
        v-for="proxy in filteredProxies"
        :key="proxy.tag"
        v-menu="generateMenus(proxy)"
        :title="proxy.tag"
      >
        <template #title-prefix
          ><input
            v-model="chosen"
            style="appearance: auto; accent-color: var(--primary-color)"
            type="checkbox"
            :value="proxy.id"
            :aria-label="proxy.tag"
            @click.stop
        /></template>
        <template #extra>
          <Dropdown align="end">
            <Button
              type="text"
              size="small"
              icon="more"
              :aria-label="t('common.more') + ' · ' + proxy.tag"
            />
            <template #overlay="{ close }">
              <div class="flex flex-col gap-2 min-w-128 p-6">
                <Button
                  type="text"
                  size="small"
                  class="justify-start"
                  @click="
                    () => {
                      close()
                      handleInspectProxy(proxy, false)
                    }
                  "
                >
                  {{ t('common.details') }}
                </Button>
                <Button
                  type="text"
                  size="small"
                  class="justify-start"
                  @click="
                    () => {
                      close()
                      handleInspectProxy(proxy, true)
                    }
                  "
                >
                  {{ t('common.edit') }}
                </Button>
                <Button
                  type="text"
                  size="small"
                  class="justify-start"
                  @click="
                    () => {
                      close()
                      handleCopyProxy(proxy)
                    }
                  "
                >
                  {{ t('share.json') }}
                </Button>
                <Button
                  type="text"
                  size="small"
                  class="justify-start"
                  @click="
                    () => {
                      close()
                      openShare([proxy.id])
                    }
                  "
                  >{{ t('share.title') }}</Button
                >
                <template v-if="manualNodeGroups.length">
                  <Divider size="small">{{ t('nodeGroups.addNode') }}</Divider>
                  <Button
                    v-for="group in manualNodeGroups"
                    :key="group.id"
                    type="text"
                    size="small"
                    class="justify-start"
                    @click="
                      () => {
                        close()
                        handleAddToManualGroup(group.id, proxy)
                      }
                    "
                  >
                    {{ group.name }}
                  </Button>
                </template>
                <Divider size="small" />
                <Button
                  type="text"
                  size="small"
                  class="justify-start text-danger"
                  @click="
                    () => {
                      close()
                      handleDeleteProxy(proxy)
                    }
                  "
                >
                  {{ t('common.delete') }}
                </Button>
              </div>
            </template>
          </Dropdown>
        </template>
        <div class="text-12 text-muted flex items-center gap-6">
          <span>{{ proxy.type }}</span>
          <Tag v-if="proxy.kind === 'endpoint'" size="small" color="blue">
            {{ t('subscribe.endpoint') }}
          </Tag>
        </div>
      </Card>
    </VueDraggable>
  </div>

  <Modal
    v-model:open="showDetails"
    size="lg"
    :submit="isEdit"
    :mask-closable="!isEdit"
    :title="isEdit ? (editId ? 'common.edit' : 'common.add') : 'common.details'"
    :on-ok="onEditEnd"
    cancel-text="common.close"
    max-height="80"
    max-width="80"
  >
    <div v-if="isEdit" class="mb-10">
      <Radio
        :model-value="editMode"
        size="small"
        :options="[
          { label: 'subscribe.customNode.modeForm', value: 'form' },
          { label: 'subscribe.customNode.modeJson', value: 'json' },
        ]"
        @update:model-value="handleSwitchEditMode(String($event))"
      />
    </div>
    <CustomNodeEditor
      v-if="isEdit && editMode === 'form'"
      v-model="nodeDraft"
      :error-field="nodeErrorField"
      :error-message="nodeErrorMessage"
    />
    <CodeEditor v-else v-model="details" lang="json" :editable="isEdit" />
  </Modal>
</template>

<style scoped>
.proxies-grid {
  display: grid;
  grid-template-columns: repeat(4, minmax(0, 1fr));
  align-content: start;
}

@container (max-width: 1024px) {
  .proxies-grid {
    grid-template-columns: repeat(3, minmax(0, 1fr));
  }
}

@container (max-width: 900px) {
  .proxies-grid {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }
}

@container (max-width: 640px) {
  .proxies-grid {
    grid-template-columns: minmax(0, 1fr);
  }
}
</style>
