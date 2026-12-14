import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { beforeEach, describe, expect, it, vi } from 'vitest'

vi.mock('@/bridge', () => ({
  Exec: vi.fn().mockResolvedValue('sing-box version 1.14.4\nTags: with_tailscale,with_quic'),
  ReadFile: vi.fn(),
  FileExists: vi.fn().mockResolvedValue(true),
  RemoveFile: vi.fn(),
  WriteFile: vi.fn().mockResolvedValue(''),
}))
vi.mock('vue-i18n', async (importOriginal) => ({
  ...(await importOriginal<typeof import('vue-i18n')>()),
  useI18n: () => ({ t: (key: string) => key }),
}))

import { ReadFile, WriteFile } from '@/bridge'
import { SubscribesFilePath } from '@/constant/app'
import { revisionOf } from '@/stores/resourceVersions'
import { useSubscribesStore } from '@/stores/subscribes'
import { message } from '@/utils'
import ProxiesEditor from '@/views/SubscribesView/components/ProxiesEditor.vue'

import TailscaleWizard from '../TailscaleWizard.vue'

const endpoint = {
  type: 'wireguard',
  tag: 'WG',
  _gui_kind: 'endpoint',
  private_key: 'old-key',
  address: ['10.0.0.2/32'],
  peers: [{ address: 'wg.example', port: 51820, public_key: 'public', reserved: [1, 2, 3] }],
  mtu: 1420,
}

function committedCache(path: string) {
  const call = vi.mocked(WriteFile).mock.calls.find(([name]) => name === SubscribesFilePath)!
  return call[2]!.Related!.find((file) => file.path === path)!.content
}
const mountEditor = (sub: App.Subscription) =>
  mount(ProxiesEditor, {
    props: { sub },
    global: {
      provide: { cancel: vi.fn(), submit: vi.fn() },
      stubs: {
        Button: { props: ['disabled'], template: '<button :disabled="disabled"><slot/></button>' },
        CodeEditor: {
          props: ['modelValue'],
          emits: ['update:modelValue'],
          template:
            '<textarea :value="modelValue" @input="$emit(\'update:modelValue\', $event.target.value)" />',
        },
      },
    },
  })

const saveEditor = async (wrapper: ReturnType<typeof mountEditor>) => {
  const exposed = wrapper.vm as unknown as {
    modalSlots: { submit: () => { props: { onClick: () => Promise<void> } } }
  }
  await exposed.modalSlots.submit().props.onClick()
  await flushPromises()
}

describe('subscription raw endpoint editor', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    vi.mocked(WriteFile).mockReset()
    vi.mocked(WriteFile).mockResolvedValue('')
    vi.mocked(ReadFile).mockReset()
  })

  it('review: editing only a node parameter invalidates the installed revision', async () => {
    const store = useSubscribesStore()
    const sub = {
      ...store.getSubscribeTemplate('provider'),
      type: 'File',
      proxies: [{ id: 'stable', tag: 'WG', type: 'wireguard', kind: 'endpoint' }],
      lastDiff: {
        version: 'installed',
        added: [],
        removed: [],
        renamed: [],
        changed: [],
        alsoRenamed: [],
        dns: false,
        reordered: false,
      },
    } as App.Subscription
    store.subscribes = [sub]
    vi.mocked(ReadFile).mockResolvedValue(JSON.stringify([endpoint]))
    const wrapper = mountEditor(sub)
    await flushPromises()
    const editor = wrapper.get('textarea')
    const value = JSON.parse(editor.element.value)
    value.endpoints[0].private_key = 'new-key'
    await editor.setValue(JSON.stringify(value))
    await saveEditor(wrapper)
    const call = committedCache(sub.path)
    expect(JSON.parse(call)[0].private_key).toBe('new-key')
    wrapper.unmount()
    expect(store.subscribes[0]!.lastDiff?.version).not.toBe('installed')
  })

  it('requires explicit route consent, keeps cancel local, and only persists on editor save', async () => {
    const store = useSubscribesStore()
    const sub = { ...store.getSubscribeTemplate('ts'), type: 'Manual' } as App.Subscription
    store.subscribes = [sub]
    vi.mocked(ReadFile).mockResolvedValue('[]')
    const w = mountEditor(sub)
    await flushPromises()
    const previous = w.get('textarea').element.value
    await w.get('button').trigger('click')
    await flushPromises()
    await w.get('[data-ts="tag"]').setValue('discard')
    await w.getComponent(TailscaleWizard).findAll('button')[0]!.trigger('click')
    expect(w.get('textarea').element.value).toBe(previous)
    await w.get('button').trigger('click')
    await flushPromises()
    await w.get('[data-ts="tag"]').setValue('device')
    await w.get('[data-ts="routes"]').setValue('192.168.8.0/24')
    expect(w.get('[data-ts="apply"]').attributes('disabled')).toBeDefined()
    await w.get('[data-ts="confirm"]').setValue(true)
    expect(w.get('[data-ts="apply"]').attributes('disabled')).toBeUndefined()
    await w.get('[data-ts="apply"]').trigger('click')
    expect(JSON.parse(w.get('textarea').element.value).endpoints[0]).toMatchObject({
      type: 'tailscale',
      tag: 'device',
      advertise_routes: ['192.168.8.0/24'],
    })
    expect(WriteFile).not.toHaveBeenCalled()
    await saveEditor(w)
    const written = committedCache(sub.path)
    expect(JSON.parse(written)[0]).toMatchObject({
      _gui_kind: 'endpoint',
      tag: 'device',
      type: 'tailscale',
    })
    w.unmount()
  })

  it('edits, saves, and reloads protocol fields, DNS metadata, and stable endpoint identities', async () => {
    const store = useSubscribesStore()
    const sub = {
      ...store.getSubscribeTemplate('Manual'),
      type: 'Manual',
      proxies: [{ id: 'stable', tag: 'WG', type: 'wireguard', kind: 'endpoint' }],
      importedDns: { servers: [{ type: 'local', tag: 'provider' }], resolver: 'provider' },
    } as App.Subscription
    store.subscribes = [sub]
    vi.mocked(ReadFile).mockResolvedValue(JSON.stringify([endpoint]))
    const wrapper = mountEditor(sub)
    await flushPromises()
    const editor = wrapper.get('textarea')
    const value = JSON.parse(editor.element.value)
    expect(value.endpoints[0]).not.toHaveProperty('_gui_kind')
    expect(value.endpoints[0].__id_in_gui).toBe('stable')
    value.endpoints[0].private_key = 'new-key'
    value.endpoints[0].tag = 'Renamed WG'
    await editor.setValue(JSON.stringify(value))
    await saveEditor(wrapper)

    const call = committedCache(sub.path)
    const saved = JSON.parse(call)
    expect(saved).toEqual([{ ...endpoint, private_key: 'new-key', tag: 'Renamed WG' }])
    expect(store.subscribes[0]!.proxies).toEqual([
      { id: 'stable', tag: 'Renamed WG', type: 'wireguard', kind: 'endpoint' },
    ])
    expect(store.subscribes[0]!.importedDns).toEqual(sub.importedDns)
    vi.mocked(ReadFile).mockResolvedValue(call)
    const reloaded = mountEditor(store.subscribes[0]!)
    await flushPromises()
    const reloadedValue = JSON.parse(reloaded.get('textarea').element.value)
    expect(reloadedValue.endpoints[0]).toMatchObject({
      private_key: 'new-key',
      mtu: 1420,
      peers: endpoint.peers,
      __id_in_gui: 'stable',
    })
    wrapper.unmount()
    reloaded.unmount()
  })
  it.each([false, true])(
    'reports transaction failure without a second rollback from the editor: %s',
    async (rollbackFails) => {
      const store = useSubscribesStore()
      const sub = {
        ...store.getSubscribeTemplate('Manual'),
        type: 'Manual',
        proxies: [{ id: 'stable', tag: 'WG', type: 'wireguard', kind: 'endpoint' }],
      } as App.Subscription
      store.subscribes = [sub]
      const previousContent = JSON.stringify([endpoint])
      vi.mocked(ReadFile).mockResolvedValue(previousContent)
      const failure = rollbackFails
        ? 'metadata write failed; restore file: rollback denied'
        : 'metadata write failed'
      vi.mocked(WriteFile).mockRejectedValueOnce(new Error(failure))
      const error = vi.spyOn(message, 'error').mockImplementation(() => undefined as never)
      const log = vi.spyOn(console, 'log').mockImplementation(() => {})
      const wrapper = mountEditor(sub)
      try {
        await flushPromises()
        const editor = wrapper.get('textarea')
        const value = JSON.parse(editor.element.value)
        value.endpoints[0].tag = 'Changed'
        await editor.setValue(JSON.stringify(value))
        await saveEditor(wrapper)
        expect(WriteFile).toHaveBeenCalledTimes(1)
        expect(WriteFile).toHaveBeenCalledWith(
          SubscribesFilePath,
          expect.any(String),
          expect.objectContaining({
            ExpectedRevisions: { [sub.path]: revisionOf(previousContent) },
          }),
        )
        expect(store.subscribes[0]!.proxies[0]!.tag).toBe('WG')
        expect(error).toHaveBeenCalledWith(failure)
      } finally {
        error.mockRestore()
        log.mockRestore()
        wrapper.unmount()
      }
    },
  )
})

it.each(['target', undefined])(
  'locates a node with brackets in tag (id=%s)',
  async (initialNodeId) => {
    setActivePinia(createPinia())
    const { default: ProxiesView } = await import('../ProxiesView.vue')
    const tag = 'HK (01)'
    const sub = {
      ...useSubscribesStore().getSubscribeTemplate('s'),
      proxies: [
        { id: 'target', type: 'trojan', tag },
        { id: 'wrong', type: 'trojan', tag: 'HK 01' },
      ],
    }
    const vm = mount(ProxiesView, {
      props: { sub, initialNodeId, initialTag: tag },
      global: {
        provide: { submit: vi.fn(), cancel: vi.fn() },
        stubs: {
          Button: true,
          Modal: true,
          Input: true,
          Card: true,
          Select: true,
          Empty: true,
          Dropdown: true,
          VirtualList: true,
          Radio: true,
          CodeEditor: true,
          Divider: true,
        },
      },
    })
    expect(
      (vm.vm.$ as any).setupState.filteredProxies.map((item: { id: string }) => item.id),
    ).toEqual(['target'])
    vm.unmount()
  },
)
