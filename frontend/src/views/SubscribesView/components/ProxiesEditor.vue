<script setup lang="ts">
import { ref, inject, h } from 'vue'
import { useI18n } from 'vue-i18n'

import { useFormDraft } from '@/hooks/useFormDraft'
import { useSubscribesStore } from '@/stores'
import { nodeEditorReader, type EditorSnapshot } from '@/stores/resourceVersions'
import { deepClone, message, omitArray, reconcileSubscriptionProxyIds, sampleID } from '@/utils'
import { extractSubscriptionConfig, subscriptionConfigForEditing } from '@/utils/subscriptionConfig'
import { parseTailscaleDocument } from '@/utils/tailscale'

import Button from '@/components/Button/index.vue'

import TailscaleWizard from './TailscaleWizard.vue'

interface Props {
  sub: App.Subscription
  startWizard?: boolean
}

const props = defineProps<Props>()

const loading = ref(false)
const proxiesText = ref('')
const ready = ref(false)
const loadError = ref('')
const previousEntries = ref<Recordable[]>([])
const sub = ref(deepClone(props.sub))

const { t } = useI18n()
const subscribeStore = useSubscribesStore()

const handleCancel = inject('cancel') as any
const handleSubmit = inject('submit') as any
const { resetBaseline } = useFormDraft(() => proxiesText.value)

const readContent = nodeEditorReader(sub.value)
let snapshot: EditorSnapshot

const wizard = ref<Recordable>()
function openWizard() {
  try {
    wizard.value = parseTailscaleDocument(proxiesText.value)
  } catch {
    message.error(t('tsWizard.invalid'))
  }
}
function updateWizard(text: string) {
  proxiesText.value = text
  wizard.value = undefined
}
const handleSave = async () => {
  if (!ready.value || loading.value || wizard.value) return
  loading.value = true
  try {
    const { proxies, id } = sub.value
    const parsed = JSON.parse(proxiesText.value)
    const { outbounds: proxiesWithId, importedDns } = extractSubscriptionConfig(parsed)
    const nextProxies = reconcileSubscriptionProxyIds(
      proxies,
      previousEntries.value,
      proxiesWithId,
      sampleID,
    )
    const next = {
      ...sub.value,
      proxies: nextProxies,
      ...(!Array.isArray(parsed) ? { importedDns } : {}),
    }
    await subscribeStore.editSubscribe(id, next, {
      snapshot,
      content: JSON.stringify(omitArray(proxiesWithId, ['__id_in_gui']), null, 2),
      assignments: [],
    })
    handleSubmit()
  } catch (error: any) {
    console.log(error)

    message.error(error.message || error)
  } finally {
    loading.value = false
  }
}

const initProxiesText = async () => {
  loadError.value = ''
  ready.value = false
  try {
    snapshot = await readContent()
    const content = snapshot.raw ?? '[]'
    const { outbounds: proxies, importedDns } = extractSubscriptionConfig(JSON.parse(content))
    previousEntries.value = proxies
    if (importedDns) sub.value.importedDns = importedDns
    const ids = new Map<string, string[]>()
    for (const proxy of sub.value.proxies) {
      if (!ids.has(proxy.tag)) ids.set(proxy.tag, [])
      ids.get(proxy.tag)!.push(proxy.id)
    }
    const proxiesWithId = proxies.map((proxy) => ({
      ...proxy,
      __id_in_gui: ids.get(proxy.tag)?.shift() || sampleID(),
    }))
    proxiesText.value = JSON.stringify(
      subscriptionConfigForEditing(proxiesWithId, sub.value.importedDns),
      null,
      2,
    )
    ready.value = true
    resetBaseline()
    if (props.startWizard) openWizard()
  } catch (error: any) {
    loadError.value = error?.message || String(error)
    message.error(error?.message || error)
  }
}

void initProxiesText()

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
        disabled: !ready.value || !!wizard.value,
        onClick: handleSave,
      },
      () => t('common.save'),
    ),
}

defineExpose({ modalSlots })
</script>

<template>
  <div ref="formRoot" class="h-full flex flex-col">
    <div v-if="!wizard" class="flex items-center flex-wrap gap-8 mb-8">
      <Button v-if="ready" size="small" @click="openWizard">{{ t('tsWizard.title') }}</Button>
      <span class="text-12 text-secondary">{{ t('subscribe.endpointEditorHint') }}</span>
    </div>
    <TailscaleWizard
      v-if="wizard"
      :doc="wizard"
      :remote="sub.type !== 'Manual'"
      @close="wizard = undefined"
      @update="updateWizard"
    />
    <CodeEditor
      v-else-if="ready"
      v-model="proxiesText"
      lang="json"
      editable
      class="flex-1 min-h-0"
    />
    <div v-else-if="loadError" class="flex-1 flex flex-col items-center justify-center gap-12 p-16">
      <div class="text-13 text-danger text-center break-all" role="alert">{{ loadError }}</div>
      <Button type="primary" size="small" @click="initProxiesText">{{ t('common.retry') }}</Button>
    </div>
    <div v-else class="flex-1 flex items-center justify-center">
      <Icon icon="loading" :size="24" class="rotation" />
    </div>
  </div>
</template>
