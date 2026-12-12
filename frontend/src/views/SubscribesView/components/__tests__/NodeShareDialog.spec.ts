// @vitest-environment jsdom
import { mount, flushPromises } from '@vue/test-utils'
import { it, expect, vi } from 'vitest'

import NodeShareDialog from '../NodeShareDialog.vue'
const { confirm, clipboard } = vi.hoisted(() => ({ confirm: vi.fn(), clipboard: vi.fn() }))
vi.mock('@/utils', () => ({ confirm, message: { success: vi.fn(), info: vi.fn() } }))
vi.mock('@/bridge', () => ({ ClipboardSetText: clipboard }))
vi.mock('vue-i18n', () => ({ useI18n: () => ({ t: (key: string) => key }) }))
it('requires confirmation, preserves checked order and falls back to manual copy', async () => {
  const wrapper = mount(NodeShareDialog, {
    props: {
      results: [{ uri: 'ss://second' }, { reason: 'unsupported_fields' }, { uri: 'ss://first' }],
    },
    global: { stubs: { Button: { template: '<button><slot/></button>' } } },
  })
  expect(wrapper.text()).not.toContain('ss://')
  expect(wrapper.text()).not.toContain('share.qr')
  confirm.mockRejectedValueOnce('cancel')
  await wrapper.find('button').trigger('click')
  await flushPromises()
  expect(clipboard).not.toHaveBeenCalled()
  expect(wrapper.find('textarea').exists()).toBe(false)
  confirm.mockResolvedValueOnce(true)
  clipboard.mockRejectedValueOnce('denied')
  await wrapper.find('button').trigger('click')
  await flushPromises()
  expect(clipboard).toHaveBeenCalledWith('ss://second\nss://first')
  expect(wrapper.get('textarea').element.value).toBe('ss://second\nss://first')
  wrapper.unmount()
})
