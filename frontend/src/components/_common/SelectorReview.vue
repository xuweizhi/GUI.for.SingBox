<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'

import type {
  SelectionReview,
  SelectionApproval,
  SelectorOrigin,
} from '@/bridge/browser/go/bridge/App'

import { useSubscribesStore } from '@/stores'
const props = defineProps<{
  review: SelectionReview
  accept: (approval: SelectionApproval) => void
}>()
const { t } = useI18n()
const subscriptions = useSubscribesStore()
function describe(origin?: SelectorOrigin) {
  if (!origin) return ''
  const id = origin.subscription
  return [
    id && t('subscribes.apply.origin', [subscriptions.getSubscribeById(id)?.name || id]),
    origin.via?.length && t('subscribes.apply.via', [origin.via.join(' → ')]),
  ]
    .filter(Boolean)
    .join(' · ')
}
const choices = ref<Record<string, string>>(Object.create(null))
const ready = computed(() =>
  props.review.groups.every(
    (g) => !g.members?.length || g.members.includes(choices.value[g.group] || ''),
  ),
)
const apply = () => {
  if (ready.value) props.accept({ token: props.review.token, choices: { ...choices.value } })
}
</script>
<template>
  <div class="flex flex-col gap-12">
    <p class="text-12 text-muted">{{ t('subscribes.apply.reviewHelp') }}</p>
    <section
      v-for="group in review.groups"
      :key="group.group"
      class="surface-inset p-12 flex flex-col gap-8"
    >
      <strong class="break-all"
        >{{ group.group }} · {{ t('subscribes.apply.currentSelection', [group.current]) }}</strong
      >
      <small v-if="group.origin" class="break-all">{{ describe(group.origin) }}</small>
      <span>{{ t('subscribes.apply.' + group.reason) }}</span>
      <details class="text-12 break-all">
        <summary class="cursor-pointer">{{ t('subscribes.apply.compare') }}</summary>
        <p>{{ t('subscribes.apply.oldMembers') }} · {{ group.previous.join(' · ') }}</p>
        <p>
          {{ t('subscribes.apply.newMembers') }} ·
          {{ group.members?.join(' · ') || t('subscribes.apply.noMembers') }}
        </p>
      </details>
      <template v-if="group.members?.length">
        <span v-if="group.suggested" class="text-12 break-all">{{
          t('subscribes.apply.suggested', [group.suggested])
        }}</span>
        <small v-if="group.proposed" class="break-all">{{ describe(group.proposed) }}</small>
        <Select
          v-model="choices[group.group]"
          :options="group.members.map((tag) => ({ label: tag, value: tag }))"
          :placeholder="t('subscribes.apply.chooseReplacement')"
        />
      </template>
      <span v-else>{{ t('subscribes.apply.groupRemoved') }}</span>
    </section>
    <span class="text-12">{{ t('subscribes.apply.transient') }}</span>
    <Button type="primary" :disabled="!ready" @click="apply">{{
      t('subscribes.apply.confirmReplacement')
    }}</Button>
  </div>
</template>
