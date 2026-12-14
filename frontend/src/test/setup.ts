import { config, enableAutoUnmount, RouterLinkStub } from '@vue/test-utils'
import { afterEach } from 'vitest'

import Button from '@/components/Button/index.vue'
import Icon from '@/components/Icon/index.vue'
import Tag from '@/components/Tag/index.vue'

// Global components and directives normally provided by the app bootstrap.
// Individual tests can still replace controls whose events they exercise.
Object.assign(config.global.components, {
  Button,
  Icon,
  Tag,
  Empty: { template: '<div><slot name="description" /></div>' },
  RouterLink: RouterLinkStub,
})
Object.assign(config.global.directives, { tips: {}, menu: {} })

const warnings = new Set<string>()
config.global.config.warnHandler = (message, _component, trace) => {
  warnings.add([message, trace.split('\n')[0]].join(' '))
}
afterEach(() => {
  if (!warnings.size) return
  const messages = [...warnings]
  warnings.clear()
  throw new Error('Unexpected Vue warnings\n' + messages.join('\n'))
})
enableAutoUnmount(afterEach)
