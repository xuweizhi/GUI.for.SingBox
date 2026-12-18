<script setup lang="ts">
import { useKernelApiStore } from '@/stores'
import { message } from '@/utils'
const kernel = useKernelApiStore()
const review = async () => {
  try {
    await kernel.restartCore()
  } catch (error: unknown) {
    message.error(error instanceof Error ? error.message : String(error))
  }
}
</script>
<template>
  <Button
    v-if="kernel.running && kernel.selectionPending"
    size="small"
    :loading="kernel.restarting"
    @click="review"
    >{{ $t('subscribes.apply.reviewApply') }}</Button
  >
</template>
