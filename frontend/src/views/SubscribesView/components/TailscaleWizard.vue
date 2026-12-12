<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'

import { Exec } from '@/bridge'
import { CoreWorkingDirectory } from '@/constant/kernel'
import { Branch } from '@/enums/app'
import { useAppSettingsStore, useProfilesStore } from '@/stores'
import { getKernelFileName, sampleID } from '@/utils'
import {
  coreTailscaleCapability,
  tailscaleDraft,
  tailscalePreview,
  writeTailscaleDraft,
} from '@/utils/tailscale'

const props = defineProps<{ doc: Recordable; remote: boolean }>()
const emit = defineEmits<{ close: []; update: [text: string] }>()
const { t } = useI18n()
const settings = useAppSettingsStore()
const profiles = useProfilesStore()
const existing = (props.doc.endpoints as Recordable[])
  .map((node, index) => ({ node, index }))
  .filter(({ node }) => node.type === 'tailscale')
const index = ref(existing[0]?.index ?? -1)
const original = computed(() => props.doc.endpoints[index.value])
const newId = sampleID()
const draft = ref(tailscaleDraft(original.value, newId))
const agreed = ref(false)
const branch = computed(() => settings.app.kernel.branch)
const capability = ref({ state: 'checking', version: '' })
watch(
  branch,
  async (value, _, cleanup) => {
    let active = true
    cleanup(() => (active = false))
    capability.value = { state: 'checking', version: '' }
    try {
      const exe = CoreWorkingDirectory + '/' + getKernelFileName(value === Branch.Alpha)
      const output = await Exec(exe, ['version'])
      if (active) capability.value = coreTailscaleCapability(output)
    } catch {
      if (active) capability.value = { state: 'unknown', version: '' }
    }
  },
  { immediate: true },
)
const profileCidrs = computed(() =>
  (profiles.currentProfile?.route?.rules ?? [])
    .filter((rule) => rule.enable && !rule.invert && rule.type === 'ip_cidr')
    .flatMap((rule) => rule.payload.split(',').map((v) => v.trim())),
)
const options = computed(() =>
  (props.doc.outbounds as Recordable[])
    .filter((node) => !['block', 'dns', 'direct'].includes(node.type))
    .map((node) => String(node.tag)),
)
const preview = computed(() =>
  tailscalePreview(props.doc, index.value, draft.value, profileCidrs.value),
)
const canSave = computed(
  () =>
    !['checking', 'unsupported'].includes(capability.value.state) &&
    !preview.value.issues.length &&
    (!preview.value.confirm || agreed.value),
)
watch(index, () => {
  draft.value = tailscaleDraft(original.value, newId)
})
watch([preview, branch], () => {
  agreed.value = false
})
function write() {
  if (!canSave.value) return
  emit('update', writeTailscaleDraft(props.doc, index.value, preview.value.endpoint))
}
</script>
<template>
  <section class="ts-editor flex-1 min-h-0">
    <div class="flex items-center flex-wrap gap-8 mb-12">
      <strong class="text-16">{{ t('tsWizard.title') }}</strong>
      <select v-if="existing.length" v-model="index" :aria-label="t('tsWizard.target')">
        <option :value="-1">＋ {{ t('tsWizard.create') }}</option>
        <option v-for="item in existing" :key="item.index" :value="item.index">
          {{ item.node.tag }}
        </option>
      </select>
      <span
        class="text-12"
        :class="capability.state === 'unsupported' ? 'text-danger' : 'text-muted'"
        role="status"
      >
        {{ branch }} {{ capability.version }} · {{ t('tsWizard.' + capability.state) }}
      </span>
    </div>
    <div v-if="remote" class="text-warning text-12 mb-10">{{ t('tsWizard.remote') }}</div>
    <div class="ts-columns">
      <fieldset>
        <legend>{{ t('tsWizard.identity') }}</legend>
        <label>{{ t('tsWizard.name') }}<input v-model="draft.tag" data-ts="tag" /></label>
        <label
          >{{ t('tsWizard.host') }}<input v-model="draft.hostname" placeholder="my-gateway"
        /></label>
        <label
          >{{ t('tsWizard.directory')
          }}<input v-model="draft.state_directory" data-ts="directory" spellcheck="false"
        /></label>
        <small>{{ t('tsWizard.dirHelp') }}</small>
        <label
          >{{ t('tsWizard.control')
          }}<input
            v-model="draft.control_url"
            type="url"
            placeholder="https://controlplane.tailscale.com"
        /></label>
        <label
          >{{ t('tsWizard.key')
          }}<input
            v-model="draft.auth_key"
            data-ts="key"
            type="password"
            autocomplete="new-password"
            :placeholder="t('tsWizard.optional')"
        /></label>
        <small>{{ t('tsWizard.login') }}</small>
        <label class="toggle"
          ><input v-model="draft.ephemeral" type="checkbox" />{{ t('tsWizard.ephemeral') }}</label
        >
      </fieldset>
      <fieldset>
        <legend>{{ t('tsWizard.routes') }}</legend>
        <label
          >{{ t('tsWizard.detour') }}
          <select v-model="draft.detour">
            <option value="">{{ t('tsWizard.none') }}</option>
            <option v-if="draft.detour && !options.includes(draft.detour)" :value="draft.detour">
              {{ draft.detour }}
            </option>
            <option v-for="tag in options" :key="tag" :value="tag">{{ tag }}</option>
          </select>
        </label>
        <label class="toggle"
          ><input v-model="draft.accept_routes" data-ts="accept" type="checkbox" />{{
            t('tsWizard.accept')
          }}</label
        >
        <label
          >{{ t('tsWizard.publish')
          }}<textarea
            v-model="draft.advertise_routes"
            data-ts="routes"
            rows="3"
            placeholder="192.168.8.0/24"
            spellcheck="false"
          />
        </label>
        <label
          >{{ t('tsWizard.exit')
          }}<input v-model="draft.exit_node" placeholder="exit-host / 100.64.0.1"
        /></label>
        <label class="toggle"
          ><input
            v-model="draft.exit_node_allow_lan_access"
            type="checkbox"
            :disabled="!draft.exit_node.trim()"
          />{{ t('tsWizard.lan') }}</label
        >
        <label class="toggle"
          ><input v-model="draft.advertise_exit_node" type="checkbox" />{{
            t('tsWizard.advertise')
          }}</label
        >
        <small>{{ t('tsWizard.routeHelp') }}</small>
      </fieldset>
    </div>
    <div class="mt-12 text-12 break-all" aria-live="polite">
      <div>
        {{ t('tsWizard.preview') }} · {{ preview.dir }} · {{ draft.tag }}
        {{ draft.detour ? '→ ' + draft.detour : '' }}
      </div>
      <div
        v-if="original && (original.state_directory || 'tailscale') !== draft.state_directory"
        class="text-warning"
      >
        {{ t('tsWizard.identityChange') }}
      </div>
      <div v-if="draft.control_url.trim().startsWith('http:')" class="text-warning">
        {{ t('tsWizard.http') }}
      </div>
      <div v-for="(issue, i) in preview.issues" :key="i" role="alert" class="text-danger">
        {{ t('tsWizard.' + issue.key) }} {{ issue.detail }}
      </div>
      <div v-for="warning in preview.warnings" :key="warning" class="text-warning">
        {{ t('tsWizard.cross') }} · {{ warning }}
      </div>
    </div>
    <div class="actions flex items-center flex-wrap gap-8 mt-12 py-8">
      <label v-if="preview.confirm" class="toggle text-12"
        ><input v-model="agreed" type="checkbox" data-ts="confirm" />{{
          t('tsWizard.confirm')
        }}</label
      >
      <Button size="small" class="ml-auto" @click="emit('close')">{{ t('common.cancel') }}</Button>
      <Button size="small" data-ts="apply" type="primary" :disabled="!canSave" @click="write">{{
        t('tsWizard.toDraft')
      }}</Button>
    </div>
  </section>
</template>
<style scoped>
.ts-editor {
  overflow: auto;
  padding: 4px 6px;
  line-height: 1.5;
}
.ts-columns {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(min(100%, 300px), 1fr));
  gap: 16px;
}
fieldset {
  min-width: 0;
  border: 1px solid var(--surface-border);
  border-radius: 10px;
  padding: 12px 16px;
  display: flex;
  flex-direction: column;
  gap: 10px;
}
legend {
  padding: 0 6px;
  font-weight: 600;
}
label {
  font-size: 13px;
  display: flex;
  flex-direction: column;
  gap: 4px;
}
label.toggle {
  flex-direction: row;
  align-items: center;
  gap: 8px;
  cursor: pointer;
}
small {
  font-size: 12px;
  color: var(--text-secondary, inherit);
  opacity: 0.8;
}
input:not([type='checkbox']),
select,
textarea {
  min-width: 0;
  max-width: 100%;
  border-radius: 6px;
  padding: 7px 8px;
  background: var(--surface-bg);
  border: 1px solid var(--surface-border);
  font: inherit;
  color: inherit;
}
textarea {
  resize: vertical;
}
option {
  background: var(--dropdown-bg);
}
.actions {
  border-top: 1px solid var(--surface-border);
}
</style>
