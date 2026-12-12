import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { VueDraggable } from 'vue-draggable-plus'

import { FileExists, ReadFile, WriteFile } from '@/bridge'
import { NodeGroupsFilePath, SubscribesFilePath } from '@/constant/app'
import { DefaultNodeGroup } from '@/constant/nodeGroup'
import { useNodeGroupsStore, useSubscribesStore } from '@/stores'
import { message } from '@/utils'

import ProxiesView from '../ProxiesView.vue'

vi.mock('@/bridge', () => ({
  FileExists: vi.fn(),
  ReadFile: vi.fn(),
  WriteFile: vi.fn(),
  RemoveFile: vi.fn(),
}))
vi.mock('vue-i18n', async (original) => ({
  ...(await original<typeof import('vue-i18n')>()),
  useI18n: () => ({ t: (key: string) => key }),
}))

const mountEditor = () => {
  const store = useSubscribesStore()
  const sub = store.getSubscribeTemplate('Manual')
  sub.proxies = [{ id: 'old', tag: 'Example', type: 'socks' }]
  store.subscribes = [sub]
  const group = { ...DefaultNodeGroup(), name: 'Test group' }
  useNodeGroupsStore().nodeGroups = [group]
  vi.mocked(ReadFile).mockResolvedValue(
    JSON.stringify([{ tag: 'Example', type: 'socks', server: 'old' }]),
  )
  return mount(ProxiesView, {
    props: { sub },
    global: {
      config: { warnHandler: () => {} },
      provide: { cancel: vi.fn(), submit: vi.fn() },
      directives: { menu: {} },
      stubs: {
        Card: { template: '<section><slot name="extra" /><slot /></section>' },
        Dropdown: { template: '<div><slot name="overlay" :close="() => {}"/></div>' },
        Modal: {
          props: ['open', 'onOk'],
          template: '<div v-if="open"><slot /><button @click="onOk">confirm</button></div>',
        },
        Button: { template: '<button><slot /></button>' },
        Input: {
          props: ['modelValue'],
          template:
            '<input :value="modelValue" @input="$emit(\'update:modelValue\', $event.target.value)"/>',
        },
        CodeEditor: {
          props: ['modelValue'],
          template:
            '<textarea :value="modelValue" @input="$emit(\'update:modelValue\', $event.target.value)"/>',
        },
        Radio: {
          props: ['modelValue', 'options'],
          template:
            '<div><button v-for="o in options" :key="o.value" @click="$emit(\'update:modelValue\', o.value)">{{ o.label }}</button></div>',
        },
        Empty: true,
        Divider: true,
        Tag: true,
        Select: true,
      },
    },
  })
}
const committedFile = (path: string) => {
  expect(WriteFile).toHaveBeenCalledTimes(1)
  const [root, , options] = vi.mocked(WriteFile).mock.calls[0]!
  expect(root).toBe(SubscribesFilePath)
  return options!.Related!.find((file) => file.path === path)!.content
}
const click = (view: ReturnType<typeof mountEditor>, label: string) =>
  view
    .findAll('button')
    .find((btn) => btn.text() === label)!
    .trigger('click')

describe('subscription node editor', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    vi.clearAllMocks()
    vi.mocked(FileExists).mockResolvedValue(false)
    vi.spyOn(message, 'info').mockImplementation(() => undefined as never)
  })
  it('updates drag availability when the visible list is filtered', async () => {
    const view = mountEditor()
    const sortable = view.getComponent(VueDraggable).vm.$.exposed as {
      option: (key: string) => boolean
    }
    expect(sortable.option('disabled')).toBe(false)
    await view.get('input').setValue('Example')
    expect(sortable.option('disabled')).toBe(true)
    await view.get('input').setValue('')
    expect(sortable.option('disabled')).toBe(false)
    view.unmount()
  })
  it('saves the replacement node and commits its group membership only with the editor', async () => {
    const view = mountEditor()
    await click(view, 'common.delete')
    await flushPromises()
    await click(view, 'subscribes.proxies.add')
    await click(view, 'subscribe.customNode.modeJson')
    await view
      .get('textarea')
      .setValue(JSON.stringify({ tag: 'Example', type: 'http', server: 'new' }))
    await click(view, 'confirm')
    await flushPromises()
    await click(view, 'Test group')
    expect(useNodeGroupsStore().nodeGroups[0]!.members).toEqual([])
    expect(WriteFile).not.toHaveBeenCalled()
    await (view.vm as any).modalSlots.submit().props.onClick()
    const sub = useSubscribesStore().subscribes[0]!
    expect(JSON.parse(committedFile(sub.path))).toEqual([
      { tag: 'Example', type: 'http', server: 'new' },
    ])
    expect(sub.proxies[0]!.id).not.toBe('old')
    expect(committedFile(NodeGroupsFilePath)).toContain(sub.proxies[0]!.id)
    expect(useNodeGroupsStore().nodeGroups[0]!.members[0]?.node_id).toBe(sub.proxies[0]!.id)
    view.unmount()
  })

  it('parses a socks5 share link directly in form mode and saves valid sing-box JSON', async () => {
    const view = mountEditor()
    await click(view, 'subscribes.proxies.add')
    await view
      .get('[data-testid="custom-node-uri"]')
      .setValue('socks5://demoUser:demoPass@209.227.81.152:443')
    await view.get('[data-testid="custom-node-parse"]').trigger('click')
    await flushPromises()
    await view.get('[data-testid="custom-node-tag"]').setValue('MySocks5')
    await click(view, 'confirm')
    await flushPromises()
    await (view.vm as any).modalSlots.submit().props.onClick()
    const sub = useSubscribesStore().subscribes[0]!
    const written = JSON.parse(committedFile(sub.path))
    expect(written).toContainEqual({
      type: 'socks',
      tag: 'MySocks5',
      server: '209.227.81.152',
      server_port: 443,
      version: '5',
      username: 'demoUser',
      password: 'demoPass',
    })
    view.unmount()
  })
})
