import { mount, flushPromises } from '@vue/test-utils'
import { it, vi, expect } from 'vitest'

import { invokeBridge } from '@/bridge/browser/shared/webui'

import ExitProbe from '../ExitProbe.vue'
vi.mock('@/bridge/browser/shared/webui', () => ({ invokeBridge: vi.fn() }))
vi.mock('vue-i18n', () => ({ useI18n: () => ({ t: (key: string) => key }) }))
it('only probes explicitly requested targets and discards results after a group change', async () => {
  const w = mount(ExitProbe, {
    props: { names: ['one', 'two'], selected: 'one', group: 'group' },
    global: { stubs: { Button: { template: '<button><slot/></button>' } } },
  })
  expect(invokeBridge).not.toHaveBeenCalled()
  await w.findAll('select')[0]!.setValue('two')
  await w.findAll('select')[1]!.setValue('6')
  vi.mocked(invokeBridge).mockResolvedValueOnce({
    ip: '2001:db8::1',
    asn: 64500,
    checkedAt: 1,
    chain: ['two', 'up'],
  })
  await w.find('button').trigger('click')
  await flushPromises()
  expect(invokeBridge).toHaveBeenCalledWith('ProbeExit', [{ proxy: 'two', family: 6 }])
  expect(w.text()).toContain('AS64500')
  expect(w.text()).toContain('two → up')
  let done!: (result: unknown) => void
  vi.mocked(invokeBridge).mockReturnValueOnce(
    new Promise((resolve) => {
      done = resolve
    }),
  )
  await w.find('button').trigger('click')
  await w.setProps({ group: 'next', names: ['other'] })
  done({ ip: 'wrong', checkedAt: 4 })
  await flushPromises()
  expect(w.text()).not.toContain('wrong')
  expect(w.find('select').element.value).toBe('other')
})
