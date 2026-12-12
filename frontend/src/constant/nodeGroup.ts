import { sampleID } from '@/utils/others'

export const DefaultNodeGroup = (): App.NodeGroup => ({
  id: sampleID(),
  name: '',
  icon: '',
  mode: 'manual',
  members: [],
  pinned_members: [],
  excluded_members: [],
  source_scope: 'all',
  subscription_ids: [],
  match_field: 'all',
  include: '',
  exclude: '',
  max_nodes: 0,
  pre_proxy_group_id: '',
  pre_proxy_behavior: 'manual',
})

export const NodeGroupMemberType = 'NodeGroup' as const
