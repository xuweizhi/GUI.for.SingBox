import { computed, ref, onScopeDispose } from 'vue'

import { subscriptionAlerts } from '@/utils/subscriptionAlerts'

export function useSubscriptionAlerts(subs: () => App.Subscription[]) {
  const now = ref(Date.now())
  const timer = setInterval(() => (now.value = Date.now()), 60000)
  onScopeDispose(() => clearInterval(timer))
  return computed(() => {
    const timestamp = Math.max(now.value, Date.now())
    return Object.fromEntries(subs().map((s) => [s.id, subscriptionAlerts(s, timestamp)]))
  })
}
