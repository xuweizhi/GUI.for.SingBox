<script setup lang="ts">
import { ref, onBeforeUnmount } from 'vue'
import { useI18n } from 'vue-i18n'

import { ClipboardSetText } from '@/bridge'
import { confirm, message } from '@/utils'
import { downloadLocal, utf8Base64, type ShareResult } from '@/utils/nodeShare'

const props = defineProps<{ results: ShareResult[] }>()
const { t } = useI18n()
const links = props.results.flatMap((r) => ('uri' in r ? [r.uri] : []))
const skipped = props.results.flatMap((r, i) => ('reason' in r ? [{ i, reason: r.reason }] : []))
const qr = ref(''),
  manual = ref(''),
  base64 = ref(false)
let closed = false
onBeforeUnmount(() => {
  closed = true
  links.length = 0
  qr.value = manual.value = ''
})
async function send(action: 'copy' | 'download' | 'qr') {
  try {
    await confirm('share.title', t('share.confirm', [links.length, skipped.length]))
  } catch {
    return
  }
  if (closed) return
  const data = links.join('\n')
  const text = base64.value ? utf8Base64(data) : data
  manual.value = qr.value = ''
  if (action === 'download') return downloadLocal('nodes.txt', text)
  if (action === 'copy') {
    try {
      await ClipboardSetText(text)
      message.success('common.copied')
    } catch {
      if (!closed) manual.value = text
    }
    return
  }
  try {
    const { default: generator } = await import('qrcode-generator')
    if (closed) return
    const code = generator(0, 'M')
    code.addData(data, 'Byte')
    code.make()
    qr.value = code.createDataURL(5)
  } catch {
    if (!closed) {
      manual.value = data
      message.info('share.tooLong')
    }
  }
}
</script>
<template>
  <div class="flex flex-col gap-12 overflow-y-auto">
    <strong>{{ t('share.confirm', [links.length, skipped.length]) }}</strong>
    <span class="text-muted">{{ t('share.warning') }}</span>
    <div v-for="s in skipped" :key="s.i">#{{ s.i + 1 }} · {{ t('share.' + s.reason) }}</div>
    <template v-if="links.length">
      <label
        ><input
          v-model="base64"
          style="appearance: auto; accent-color: var(--primary-color)"
          type="checkbox"
          @change="manual = qr = ''"
        />
        Base64</label
      >
      <div class="flex flex-wrap gap-8">
        <Button type="primary" @click="send('copy')">{{ t('share.copy') }}</Button>
        <Button @click="send('download')">{{ t('share.save') }}</Button>
        <Button v-if="results.length === 1 && !base64" @click="send('qr')">{{
          t('share.qr')
        }}</Button>
      </div>
      <label v-if="manual"
        >{{ t('share.manual') }}<textarea class="w-full" readonly :value="manual" rows="5" />
      </label>
      <img v-if="qr" style="max-width: 100%; align-self: center" :src="qr" :alt="t('share.qr')" />
    </template>
  </div>
</template>
