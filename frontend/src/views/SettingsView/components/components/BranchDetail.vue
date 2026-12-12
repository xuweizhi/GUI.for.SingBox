<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'

import { Branch } from '@/enums/app'
import { useCoreBranch } from '@/hooks/useCoreBranch'
import { useAppSettingsStore } from '@/stores'

import SwitchBranch from './SwitchBranch.vue'

const props = defineProps<{ isAlpha: boolean }>()
const branch = computed(() => (props.isAlpha ? Branch.Alpha : Branch.Main))
const settings = useAppSettingsStore()
const emit = defineEmits(['config'])
const { t } = useI18n()
const { status, remote, loading, running, busy, error, run, refreshVersions, openReleasePage } =
  useCoreBranch(props.isAlpha)
</script>
<template>
  <Card :title="isAlpha ? 'Alpha' : 'Stable'" :selected="settings.app.kernel.branch === branch">
    <template #extra
      ><SwitchBranch v-if="!busy && status && !status.blocked" :branch="branch"
    /></template>
    <p class="text-12 text-secondary">
      {{ t(isAlpha ? 'settings.kernel.alpha' : 'settings.kernel.stable') }}
    </p>
    <div class="flex flex-wrap items-center gap-8 min-h-38 py-6">
      <Tag>{{ t('settings.kernel.local') }} · {{ status?.version || '—' }}</Tag>
      <Tag>{{ t('settings.kernel.remote') }} · {{ remote?.version || '—' }}</Tag>
      <span v-if="status?.running">PID {{ status.pid }}</span>
    </div>
    <div v-if="running">{{ t('service.' + running.phase) }}</div>
    <strong v-else-if="status?.blocked">{{ t('upgrade.' + status.blocked) }}</strong>
    <div v-else-if="error">{{ t('upgrade.' + error) }}</div>
    <div v-if="status?.recovery" class="break-all text-12">
      <strong
        >{{ status.branch }} · {{ status.recovery.phase }} · PID
        {{ status.recovery.originalPid || '—' }}</strong
      >
      <p>SHA-256 {{ status.recovery.oldDigest || '—' }} → {{ status.recovery.newDigest }}</p>
      {{ t('upgrade.manual') }}
    </div>
    <div v-if="status && !status.blocked" class="flex flex-wrap gap-8 items-center">
      <Button
        v-if="remote && remote.version !== status.version"
        :disabled="busy || loading"
        size="small"
        @click="run('PrepareCoreUpgrade')"
        >{{ t('upgrade.prepare') }}</Button
      >
      <Button
        v-if="status.candidate.id"
        :disabled="busy"
        size="small"
        type="primary"
        @click="run('ApplyCoreUpgrade')"
        >{{ t(status.running ? 'upgrade.restart' : 'upgrade.install') }}
        {{ status.candidate.version }}</Button
      >
      <Button
        v-if="status.previous.id"
        :disabled="busy"
        size="small"
        @click="run('RollbackCoreUpgrade')"
        >{{ t('upgrade.previous') }} {{ status.previous.version }}</Button
      >
      <small v-if="!status.hasConfig">{{ t('upgrade.versionOnly') }}</small>
      <small v-if="!status.version">{{ t('upgrade.first') }}</small>
    </div>
    <div v-if="status?.result" class="text-12 text-muted py-6">
      {{ new Date(status.result.at).toLocaleString() }} · {{ t('upgrade.' + status.result.phase) }}
      <span v-if="status.result.filesRestored"> · {{ t('upgrade.filesRestored') }}</span>
      <span v-if="status.result.coreRestarted"> · {{ t('upgrade.coreRestarted') }}</span>
      <strong v-if="status.result.restartRequired"> · {{ t('upgrade.restartRequired') }}</strong>
    </div>
    <div class="resource-card-footer">
      <Button
        type="text"
        size="small"
        icon="refresh"
        :disabled="busy"
        :loading="loading"
        @click="refreshVersions()"
        >{{ t('common.refresh') }}</Button
      >
      <Button
        v-tips="'settings.kernel.linkTip'"
        :aria-label="t('settings.kernel.linkTip')"
        icon="link"
        type="text"
        size="small"
        @click="openReleasePage"
      />
      <Button
        v-tips="'settings.kernel.config.name'"
        :aria-label="t('settings.kernel.config.name')"
        icon="settings3"
        type="text"
        size="small"
        :disabled="busy"
        @click="emit('config')"
      />
    </div>
  </Card>
</template>
