import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { expect, it, vi } from 'vitest'
import { parse } from 'yaml'

vi.mock('@/bridge', () => ({ ReadFile: vi.fn(), WriteFile: vi.fn().mockResolvedValue('') }))
vi.mock('vue-i18n', async (importOriginal) => ({
  ...(await importOriginal<typeof import('vue-i18n')>()),
  useI18n: () => ({ t: (key: string, params?: string[]) => [key, ...(params ?? [])].join(' ') }),
}))
import { WriteFile } from '@/bridge'
import { useNodeGroupsStore } from '@/stores/nodeGroups'
import { useSubscribesStore } from '@/stores/subscribes'
import { message } from '@/utils/interaction'

import RegionGroupWizard from '../RegionGroupWizard.vue'

it('persists the excluded identity even when it is no longer visible in the preview', async () => {
  setActivePinia(createPinia())
  useSubscribesStore().subscribes = [
    {
      id: 'a',
      name: 'source',
      proxies: [
        { id: '1', type: 'trojan', tag: '香港→日本' },
        { id: '2', type: 'trojan', tag: 'HK01' },
      ],
    } as App.Subscription,
  ]
  const groups = useNodeGroupsStore()
  const close = vi.fn()
  const success = vi.spyOn(message, 'success').mockImplementation(() => undefined as never)
  const view = mount(RegionGroupWizard, {
    global: { provide: { submit: close }, stubs: { Button: true, Input: true, Empty: true } },
  })
  const advance = async () => {
    const slots = (
      view.vm as unknown as {
        modalSlots: { submit: () => { props: { onClick: () => Promise<void> } } }
      }
    ).modalSlots
    await slots.submit().props.onClick()
    await flushPromises()
  }
  try {
    await advance()
    const hk = view.findAll('details label').find((item) => item.text() === 'regions.exclude HK')!
    await hk.get('input').setValue(true)
    expect(view.text()).toContain('HK · 1')
    await advance()
    expect(WriteFile).not.toHaveBeenCalled()
    await advance()
    expect(close).toHaveBeenCalledOnce()
    expect(WriteFile).toHaveBeenCalledOnce()
    const [saved] = parse(vi.mocked(WriteFile).mock.calls[0]![1])
    expect(saved.excluded_members).toEqual([
      { subscription_id: 'a', node_id: '1', last_known_tag: '香港→日本' },
    ])
    expect(
      groups.nodeGroups.map((g) => groups.resolveGroup(g).nodes.map((n) => n.proxy.id)),
    ).toEqual([['2'], ['1']])
  } finally {
    success.mockRestore()
    view.unmount()
  }
})
