import { computed, onScopeDispose, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'

import {
  GetCoreRelease,
  GetCoreUpgradeStatus,
  startUpgrade,
  type CoreRelease,
  type UpgradeAction,
  type UpgradeStatus,
} from '@/bridge/browser/go/bridge/App'

import { BrowserOpenURL } from '@/bridge'
import { Branch } from '@/enums/app'
import { useOperationsStore } from '@/stores/operations'
import { confirm, message, sampleID } from '@/utils'
import { GetRequestProxy } from '@/utils/helper'
export { parseReleaseSha256 } from '@/utils/releaseAsset'

export const parseCoreVersionOutput = (output: string) =>
  output.match(/\bversion\s+v?(\S+)/i)?.[1] || ''

export function useCoreBranch(isAlpha = false) {
  const branch = isAlpha ? Branch.Alpha : Branch.Main
  const ops = useOperationsStore()
  const { t } = useI18n()
  const status = ref<UpgradeStatus>()
  const remote = ref<CoreRelease>()
  const loading = ref(false),
    submitting = ref(false),
    error = ref('')
  const running = computed(() => ops.active.find((o) => o.kind === 'coreUpgrade'))
  const busy = computed(() => !!running.value || submitting.value)
  let epoch = 0
  onScopeDispose(() => epoch++)
  async function refreshVersions(fetchRemote = true) {
    const n = ++epoch
    loading.value = true
    error.value = ''
    try {
      const data = await GetCoreUpgradeStatus(branch)
      if (epoch !== n) return
      status.value = data
      if (fetchRemote && !data.blocked) {
        remote.value = undefined
        const release = await GetCoreRelease(branch, await GetRequestProxy())
        if (epoch === n) remote.value = release
      }
    } catch {
      if (epoch === n) error.value = status.value ? 'download' : 'unavailable'
    } finally {
      if (epoch === n) loading.value = false
    }
  }
  watch(
    () => ops.lastUpgrade?.id,
    (id) => {
      if (id) void refreshVersions(!remote.value)
    },
  )
  async function run(action: UpgradeAction) {
    const snap = status.value,
      release = remote.value
    if (!snap || snap.blocked || busy.value) return
    const prepare = action === 'PrepareCoreUpgrade'
    const target = action === 'RollbackCoreUpgrade' ? snap.previous : snap.candidate
    if (prepare ? !release : !target.id) return
    const details = prepare
      ? [release!.name, release!.uploader, release!.sha]
      : [
          branch,
          snap.version || '—',
          target.version,
          snap.running ? 'PID ' + snap.pid : t('upgrade.noRestart'),
          snap.previous.version || '—',
          target.digest,
        ]
    const prompt = prepare
      ? t('upgrade.verify', details) +
        (release!.uploader === 'github-actions[bot]' ? '' : ' ' + t('settings.kernel.risk'))
      : t(snap.running ? 'upgrade.interrupt' : 'upgrade.confirm', details)
    submitting.value = true
    try {
      try {
        await confirm('service.coreUpgrade', prompt)
      } catch {
        return
      }
      await startUpgrade(action, {
        branch,
        requestId: sampleID(),
        expected: snap.expected,
        ...(prepare
          ? { release, confirmed: true, proxy: await GetRequestProxy() }
          : { candidateId: target.id }),
      })
      await ops.refresh()
      message.info('upgrade.submitted')
    } catch {
      message.error('upgrade.unavailable')
    } finally {
      submitting.value = false
    }
  }
  const openReleasePage = () =>
    BrowserOpenURL('https://github.com/SagerNet/sing-box/releases' + (isAlpha ? '' : '/latest'))
  void refreshVersions()
  return { status, remote, loading, running, busy, error, run, refreshVersions, openReleasePage }
}
