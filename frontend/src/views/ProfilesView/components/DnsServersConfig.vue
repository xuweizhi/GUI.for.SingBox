<script lang="ts" setup>
import { computed, h, ref, type VNode } from 'vue'
import { useI18n } from 'vue-i18n'

import { DraggableOptions } from '@/constant/app'
import { DnsServerTypeOptions } from '@/constant/kernel'
import { DefaultDnsServer } from '@/constant/profile'
import { DnsServer } from '@/enums/kernel'
import { useBool } from '@/hooks'
import { useKeyValidation } from '@/hooks/useKeyValidation'
import { confirm, deepClone, generateDnsServerURL, message } from '@/utils'
import { dnsReferences } from '@/utils/profileReferences'

import Tag from '@/components/Tag/index.vue'

interface Props {
  profile: App.Profile
  outboundOptions: { label: string; value: string }[]
  serversOptions: { label: string; value: string }[]
}

const props = defineProps<Props>()

const model = defineModel<App.DnsServerConfig[]>({ required: true })

let serverId = 0
const fields = ref<App.DnsServerConfig>(DefaultDnsServer())

const isSupportDetourAndDomainResolver = computed(() => {
  return [
    DnsServer.Local,
    DnsServer.Tcp,
    DnsServer.Udp,
    DnsServer.Tls,
    DnsServer.Quic,
    DnsServer.Https,
    DnsServer.H3,
    DnsServer.Dhcp,
  ].includes(fields.value.type as any)
})

const isSupportServerAndPort = computed(() => {
  return [
    DnsServer.Tcp,
    DnsServer.Udp,
    DnsServer.Tls,
    DnsServer.Quic,
    DnsServer.Https,
    DnsServer.H3,
  ].includes(fields.value.type as any)
})

const isSupportPath = computed(() =>
  [DnsServer.Https, DnsServer.H3].includes(fields.value.type as any),
)

const { t } = useI18n()
const [showEditModal] = useBool(false)

const handleAdd = () => {
  serverId = -1
  fields.value = DefaultDnsServer()
  showEditModal.value = true
}

defineExpose({ handleAdd })

const discardedFields = computed(() => {
  const server = props.profile.native?.dnsServers?.find((s) => s._gui_id === fields.value.id)
  if (!server || !server.type || server.type === fields.value.type) return []
  const shared = ['_gui_id', 'type', 'tag', 'server', 'server_port', 'detour', 'domain_resolver']
  const removed = Object.keys(server).filter((key) => !shared.includes(key))
  if (typeof server.domain_resolver === 'object') removed.push('domain_resolver.*')
  return removed
})

const keyError = useKeyValidation()
const handleAddEnd = () => {
  const error = keyError()
  if (error) {
    message.warn(t(error))
    return false
  }
  fields.value.tag = fields.value.tag.trim()
  if (!fields.value.tag) {
    message.warn('workspace.required')
    return false
  }
  const duplicate = model.value.findIndex((s, i) => i !== serverId && s.tag === fields.value.tag)
  if (duplicate >= 0) {
    message.warn(t('profileSimple.duplicateTag', [fields.value.tag, `dns[${duplicate}]`]))
    return false
  }
  if (isSupportServerAndPort.value && !fields.value.server.trim()) {
    message.warn('workspace.required')
    return false
  }
  if (serverId !== -1) {
    model.value[serverId] = fields.value
  } else {
    model.value.unshift(fields.value)
  }
}

const handleEdit = (index: number) => {
  serverId = index
  fields.value = deepClone(model.value[index]!)
  showEditModal.value = true
}

const handleDeleteRule = async (index: number) => {
  const server = model.value[index]
  if (!server) return
  const refs = dnsReferences(props.profile).filter(
    (ref) => ref.id === server.id && !ref.path.endsWith('.service_dns_server_id'),
  )
  if (refs.length) {
    message.error(t('profileSimple.inUse', [server.tag, refs.map((r) => r.path).join(', ')]))
    return
  }
  const linked = props.profile.route.rules.filter((r) => r.service_dns_server_id === server.id)
  if (linked.length) {
    try {
      await confirm(
        t('common.delete'),
        t('profileSimple.unlinkDns', [server.tag, linked.map((r) => r.payload).join(', ')]),
        { type: 'text', danger: true },
      )
    } catch {
      return
    }
    linked.forEach((rule) => {
      delete rule.service_dns_server_id
    })
  }
  const current = model.value.indexOf(server)
  if (current !== -1) model.value.splice(current, 1)
}

const renderServer = (server: App.DnsServerConfig) => {
  const { tag, detour } = server
  const children: VNode[] = [
    h(Tag, { color: 'cyan' }, () => tag),
    h(Tag, () => generateDnsServerURL(server)),
  ]
  if (detour) {
    const tag = props.outboundOptions.find((v) => v.value === detour)?.label || detour
    children.push(h(Tag, { color: 'default' }, () => tag))
  }
  return h('div', { class: 'font-bold flex flex-wrap items-center gap-4 flex-1 min-w-0' }, children)
}
</script>
<template>
  <Empty v-if="model.length === 0">
    <template #description>
      <Button icon="add" type="primary" size="small" @click="handleAdd">
        {{ t('common.add') }}
      </Button>
    </template>
  </Empty>

  <template v-else>
    <div class="flex justify-end mb-8">
      <Button icon="add" type="primary" size="small" @click="handleAdd">
        {{ t('common.add') }}
      </Button>
    </div>

    <div v-draggable="[model, DraggableOptions]">
      <Card v-for="(server, index) in model" :key="server.id" flush class="mb-6">
        <div class="flex items-center py-6 gap-6">
          <Icon icon="drag" :size="15" color="var(--muted-color)" class="cursor-move shrink-0" />
          <component :is="renderServer(server)" />
          <div class="ml-auto shrink-0 flex items-center gap-2">
            <Button
              icon="edit"
              type="text"
              size="small"
              :aria-label="t('common.edit')"
              @click="handleEdit(index)"
            />
            <Button
              icon="delete"
              icon-color="var(--danger-color)"
              type="text"
              size="small"
              :aria-label="t('common.delete')"
              @click="handleDeleteRule(index)"
            />
          </div>
        </div>
      </Card>
    </div>
  </template>

  <Modal
    v-model:open="showEditModal"
    size="drawer"
    :on-ok="handleAddEnd"
    title="kernel.dns.tab.servers"
  >
    <div class="flex flex-col">
      <div class="form-item">
        {{ t('kernel.dns.type.name') }}
        <Select v-model="fields.type" :options="DnsServerTypeOptions" />
      </div>
      <p v-if="discardedFields.length" role="alert" class="text-[var(--warning-color)]">
        {{ t('profileSimple.protocolFields', [discardedFields.join(', ')]) }}
      </p>
      <div class="form-item">
        {{ t('kernel.dns.tag') }}
        <Input v-model="fields.tag" autofocus />
      </div>
      <template v-if="isSupportDetourAndDomainResolver">
        <div class="form-item">
          {{ t('kernel.dns.domain_resolver') }}
          <Select
            v-model="fields.domain_resolver"
            :options="serversOptions.filter((option) => option.value !== fields.id)"
            clearable
          />
        </div>
        <div class="form-item">
          {{ t('kernel.dns.detour') }}
          <Select v-model="fields.detour" :options="outboundOptions" clearable />
        </div>
        <template v-if="isSupportServerAndPort">
          <div class="form-item">
            {{ t('kernel.dns.server') }}
            <Input v-model="fields.server" placeholder="192.168.1.1,223.5.5.5" />
          </div>
          <div class="form-item">
            {{ t('kernel.dns.server_port') }}
            <Input v-model="fields.server_port" placeholder="53,853,443,784" />
          </div>
          <div v-if="isSupportPath" class="form-item">
            {{ t('kernel.dns.path') }}
            <Input v-model="fields.path" placeholder="/dns-query" />
          </div>
        </template>
      </template>
      <template v-if="fields.type === DnsServer.Hosts">
        <div :class="{ 'items-start': fields.hosts_path.length !== 0 }" class="form-item">
          {{ t('kernel.dns.hosts_path') }}
          <InputList v-model="fields.hosts_path" placeholder="/etc/hosts,c:\...\hosts" />
        </div>
        <div
          :class="{ 'items-start': Object.keys(fields.predefined).length !== 0 }"
          class="form-item"
        >
          {{ t('kernel.dns.predefined') }}
          <KeyValueEditor
            v-model="fields.predefined"
            :placeholder="['google.com', '127.0.0.1,::1']"
          />
        </div>
      </template>
      <div v-else-if="fields.type === DnsServer.Dhcp" class="form-item">
        {{ t('kernel.dns.interface') }}
        <Input v-model="fields.interface" placeholder="wlan0,eth0" />
      </div>
      <template v-else-if="fields.type === DnsServer.FakeIP">
        <div class="form-item">
          {{ t('kernel.dns.inet4_range') }}
          <Input v-model="fields.inet4_range" placeholder="198.18.0.0/15" clearable>
            <template #suffix>
              <Button
                size="small"
                type="text"
                icon="reset"
                @click="fields.inet4_range = '198.18.0.0/15'"
              />
            </template>
          </Input>
        </div>
        <div class="form-item">
          {{ t('kernel.dns.inet6_range') }}
          <Input v-model="fields.inet6_range" placeholder="fc00::/18" clearable>
            <template #suffix>
              <Button
                size="small"
                type="text"
                icon="reset"
                @click="fields.inet6_range = 'fc00::/18'"
              />
            </template>
          </Input>
        </div>
      </template>
    </div>
  </Modal>
</template>
