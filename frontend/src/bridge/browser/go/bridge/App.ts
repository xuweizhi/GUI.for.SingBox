import { transferCatalog } from '@/utils/selectorCatalog'

import type {
  StatisticsOptions,
  StatisticsStatus,
  StatisticsReport,
  StatisticsQuery,
} from '@/types/statistics'

import { invokeBridge } from '../../shared/webui'

type FlagResult = {
  flag: boolean
  data: string
}

type HTTPResult = {
  flag: boolean
  status: number
  headers: Record<string, string[]>
  body: string
}

const flagResult = (method: string, args: unknown[] = []) => invokeBridge<FlagResult>(method, args)

export const AbsolutePath = (arg1: string) => flagResult('AbsolutePath', [arg1])
export const CloseMMDB = (arg1: string, arg2: string) => flagResult('CloseMMDB', [arg1, arg2])
export const CopyFile = (arg1: string, arg2: string) => flagResult('CopyFile', [arg1, arg2])
export const ClearScheduledTaskWorkerLogs = () => flagResult('ClearScheduledTaskWorkerLogs')
export const Download = (
  arg1: string,
  arg2: string,
  arg3: string,
  arg4: Record<string, string>,
  arg5: string,
  arg6: Record<string, any>,
) => invokeBridge<HTTPResult>('Download', [arg1, arg2, arg3, arg4, arg5, arg6])
export const Exec = (arg1: string, arg2: string[], arg3: Record<string, any>) =>
  flagResult('Exec', [arg1, arg2, arg3])
export const ExecBackground = (
  arg1: string,
  arg2: string[],
  arg3: string,
  arg4: string,
  arg5: Record<string, any>,
) =>
  flagResult('ExecBackground', [
    arg1,
    arg2,
    arg3,
    arg4,
    arg5?.Candidate?.catalog
      ? {
          ...arg5,
          Candidate: { ...arg5.Candidate, catalog: transferCatalog(arg5.Candidate.catalog) },
        }
      : arg5,
  ])
export const FileExists = (arg1: string) => flagResult('FileExists', [arg1])
export const FileSHA256 = (arg1: string) => flagResult('FileSHA256', [arg1])
export const GetStatisticsStatus = () => invokeBridge<StatisticsStatus>('GetStatisticsStatus')
export const QueryStatistics = (range: StatisticsQuery) =>
  invokeBridge<StatisticsReport>('QueryStatistics', [range])
export const SetStatisticsOptions = (options: StatisticsOptions, version: string) =>
  invokeBridge<StatisticsStatus>('SetStatisticsOptions', [options, version])
export const ClearStatistics = (confirmed: boolean, version: string) =>
  invokeBridge<StatisticsStatus>('ClearStatistics', [confirmed, version])

export type CoreApplySnapshotData = {
  pid: number
  started: number
  active: string
  sources: string
  runtime: string
}
export const CoreApplySnapshot = () => invokeBridge<CoreApplySnapshotData>('CoreApplySnapshot')
export const CoreSelectionStamp = () => invokeBridge<string>('CoreSelectionStamp')
export type SelectorOrigin = { subscription?: string; via?: string[] }
export type SelectionReview = {
  token: string
  groups: {
    group: string
    current: string
    suggested?: string
    reason: string
    members: string[] | null
    previous: string[]
    origin?: SelectorOrigin
    proposed?: SelectorOrigin
  }[]
}
export type SelectionApproval = { token: string; choices: Record<string, string> }
export const DiscardSelectionPreview = (operation: string, token: string) =>
  invokeBridge<void>('DiscardSelectionPreview', [operation, token])

export const ApplyCoreCandidate = (
  expected: CoreApplySnapshotData,
  operation: string,
  profile: string,
  catalog: unknown,
  automatic = false,
  revisions?: Record<string, string>,
  protection?: { subscription?: boolean; startSelection?: string; approval?: SelectionApproval },
) =>
  invokeBridge<{
    pid: number
    state: 'applied' | 'restored' | 'unchanged' | 'pending'
    reason?: string
    review?: SelectionReview
  }>('ApplyCoreCandidate', [
    {
      expected,
      operation,
      profile,
      catalog: transferCatalog(catalog),
      automatic,
      revisions,
      ...protection,
    },
  ])

export const CoreStartTime = () => invokeBridge<number>('CoreStartTime', [])

export const FindOwnedCore = (branch: string, args: string[]) =>
  invokeBridge<number>('FindOwnedCore', [branch, args])
export const StopOwnedCore = (pid: number, timeout = 10) =>
  invokeBridge<void>('StopOwnedCore', [pid, timeout])
export const FindListeningProcess = (arg1: number) => flagResult('FindListeningProcess', [arg1])
export const GetEnv = () => invokeBridge<any>('GetEnv')
export const GetInterfaces = () => flagResult('GetInterfaces')
export const GetScheduledTaskWorkerLogs = () => flagResult('GetScheduledTaskWorkerLogs')
export const GetScheduledTaskWorkerStatus = () => flagResult('GetScheduledTaskWorkerStatus')
export const GetSystemProxy = () => flagResult('GetSystemProxy')
export const GetSystemProxyBypass = () => flagResult('GetSystemProxyBypass')
export const IsStartup = () => invokeBridge<boolean>('IsStartup')
export const KillProcess = (arg1: number, arg2: number) => flagResult('KillProcess', [arg1, arg2])
export const ListServer = () => flagResult('ListServer')
export const MakeDir = (arg1: string) => flagResult('MakeDir', [arg1])
export const MoveFile = (arg1: string, arg2: string) => flagResult('MoveFile', [arg1, arg2])
export const OpenMMDB = (arg1: string, arg2: string) => flagResult('OpenMMDB', [arg1, arg2])
export const ProcessInfo = (arg1: number) => flagResult('ProcessInfo', [arg1])
export const ProcessMemory = (arg1: number) => flagResult('ProcessMemory', [arg1])
export const QueryMMDB = (arg1: string, arg2: string, arg3: string) =>
  flagResult('QueryMMDB', [arg1, arg2, arg3])
export const ReadCoreLog = () => invokeBridge<string>('ReadCoreLog')
export const ReadDir = (arg1: string) => flagResult('ReadDir', [arg1])
export const ReadFile = (arg1: string, arg2: Record<string, any>) =>
  flagResult('ReadFile', [arg1, arg2])
export const ClaimLocalTask = (id: string, spec: string, occurrence: number) =>
  invokeBridge<App.ScheduledTask | null>('ClaimLocalTaskSnapshot', [id, spec, occurrence])
export const PreviewScheduledTask = (task: App.ScheduledTask, saved: boolean) =>
  invokeBridge<{ backend: boolean; zone: string; times: number[]; reason?: string }>(
    'PreviewScheduledTask',
    [task, saved],
  )
export const RecordScheduledTaskLog = (arg1: string) => flagResult('RecordScheduledTaskLog', [arg1])
type SubscriptionUsageReport = Pick<
  App.Subscription,
  | 'upload'
  | 'download'
  | 'total'
  | 'expire'
  | 'usageFields'
  | 'usageUpdatedAt'
  | 'usageSnapshotFields'
  | 'announcement'
  | 'announcementAt'
> & { reported: boolean }

export const RefreshSubscriptionUsage = (id: string, proxy: string, userAgent: string) =>
  invokeBridge<SubscriptionUsageReport>('RefreshSubscriptionUsage', [id, proxy, userAgent])
export const UpdateSubscriptionSettings = (
  id: string,
  changes: Record<string, { before: unknown; after: unknown }>,
) => invokeBridge<void>('UpdateSubscriptionSettings', [id, changes])
export const ReloadScheduledTaskWorker = () => flagResult('ReloadScheduledTaskWorker')
export const RemoveFile = (arg1: string) => flagResult('RemoveFile', [arg1])
export const ReleaseResourceCache = (path: string, digest: string, localSource: string) =>
  invokeBridge<void>('ReleaseResourceCache', [path, digest, localSource])
export const Requests = (
  arg1: string,
  arg2: string,
  arg3: Record<string, string>,
  arg4: string,
  arg5: Record<string, any>,
) => invokeBridge<HTTPResult>('Requests', [arg1, arg2, arg3, arg4, arg5])
export const RestartApp = () => flagResult('RestartApp')
export const RunScheduledTaskWorker = (arg1: string) => flagResult('RunScheduledTaskWorker', [arg1])
export const StartServer = (arg1: string, arg2: string, arg3: Record<string, any>) =>
  flagResult('StartServer', [arg1, arg2, arg3])
export const StopServer = (arg1: string) => flagResult('StopServer', [arg1])
export const TcpPing = (arg1: string, arg2: Record<string, any>) =>
  flagResult('TcpPing', [arg1, arg2])
export const TcpRequest = (arg1: string, arg2: string, arg3: Record<string, any>) =>
  flagResult('TcpRequest', [arg1, arg2, arg3])
export const UdpRequest = (arg1: string, arg2: string, arg3: Record<string, any>) =>
  flagResult('UdpRequest', [arg1, arg2, arg3])
export const UnzipGZFile = (arg1: string, arg2: string) => flagResult('UnzipGZFile', [arg1, arg2])
export const UnzipTarGZFile = (arg1: string, arg2: string) =>
  flagResult('UnzipTarGZFile', [arg1, arg2])
export const UnzipZIPFile = (arg1: string, arg2: string) => flagResult('UnzipZIPFile', [arg1, arg2])
export const Upload = (
  arg1: string,
  arg2: string,
  arg3: string,
  arg4: Record<string, string>,
  arg5: string,
  arg6: Record<string, any>,
) => invokeBridge<HTTPResult>('Upload', [arg1, arg2, arg3, arg4, arg5, arg6])
export const WriteFile = (arg1: string, arg2: string, arg3: Record<string, any>) =>
  flagResult('WriteFile', [arg1, arg2, arg3])

export const CommitSubscriptionBatch = async (
  request: import('@/utils/subscriptionBatch').BatchRequest,
): Promise<import('@/utils/subscriptionBatch').BatchResponse> => {
  const method = 'CommitSubscriptionBatch'
  const args = [request]
  if (new TextEncoder().encode(JSON.stringify({ method, args })).byteLength > 16 * 1024 * 1024)
    return { ok: false, code: 'oversize' }
  return invokeBridge(method, args)
}

export const SubscriptionProbeTargets = (
  pid: number,
  profile: string,
  versions: Record<string, string>,
) =>
  invokeBridge<{ names: string[]; skipped: number; unavailable: number }>(
    'SubscriptionProbeTargets',
    [{ pid, profile, versions }],
  )

export type WebSession = {
  id: string
  created: number
  seen: number
  expires: number
  current: boolean
}
export const ListWebSessions = () => invokeBridge<WebSession[]>('ListWebSessions')
export const RevokeWebSession = (id: string) => invokeBridge<WebSession[]>('RevokeWebSession', [id])
export const RevokeOtherWebSessions = () => invokeBridge<WebSession[]>('RevokeOtherWebSessions')
export const GetRuntimeStatus = () =>
  invokeBridge<{
    running: boolean
    worker: boolean
    scheduler: boolean
    recovery: boolean
    recoveredUpgrade: boolean
  }>('GetRuntimeStatus')
export type Operation = {
  id: string
  summary?: import('@/bridge/app').SubscriptionOutcome
  kind: 'nodeProbe' | 'scheduledSubscription' | 'subscriptionWorkflow' | 'coreUpgrade'
  state: string
  phase: string
  revision: number
  startedAt: number
  finishedAt?: number
  completed?: number
  total?: number
  failed?: number
  cancellable: boolean
  resultCode?: string
}
export const ListOperations = () =>
  invokeBridge<{ instance: string; revision: number; items: Operation[] }>('ListOperations')
export const CancelOperation = (id: string) => invokeBridge<string>('CancelOperation', [id])
export const GetOperation = (id: string) => invokeBridge<Operation>('GetOperation', [id])

export type WorkflowMode = 'inherit' | 'none' | 'system' | 'kernel' | 'custom'
export type WorkflowAction = 'save' | 'apply' | 'apply-test'
export interface SubscriptionWorkflow {
  id: string
  name: string
  subscriptionIds: string[]
  requestMode: WorkflowMode
  afterUpdate: WorkflowAction
}
export interface WorkflowList {
  version: 1
  revision: string
  items: SubscriptionWorkflow[]
}
export interface WorkflowSource {
  id: string
  requestMode: Exclude<WorkflowMode, 'inherit'> | 'file' | ''
  customProxySource?: 'subscription' | 'global'
  afterUpdate: WorkflowAction
  executor: 'server' | 'web' | 'blocked'
  reason?: string
  pending?: boolean
  script?: boolean
}
export interface WorkflowPreview {
  id: string
  token?: string
  expires?: number
  subscriptionRevision: string
  executor: WorkflowSource['executor']
  application: 'save' | 'web' | 'server' | 'review'
  items: WorkflowSource[]
}
export interface WorkflowResult {
  workflowId: string
  items: {
    id: string
    state: 'saved' | 'unchanged' | 'uncommitted' | 'failed'
    retryable: boolean
    changes?: {
      added: number
      changed: number
      renamed: number
      removed: number
      dns: boolean
      reordered: boolean
    }
  }[]
}
export const ListSubscriptionWorkflows = () =>
  invokeBridge<WorkflowList>('ListSubscriptionWorkflows')
export const SaveSubscriptionWorkflow = (item: SubscriptionWorkflow, revision: string) =>
  invokeBridge<WorkflowList>('SaveSubscriptionWorkflow', [item, revision])
export const DeleteSubscriptionWorkflow = (id: string, revision: string) =>
  invokeBridge<WorkflowList>('DeleteSubscriptionWorkflow', [id, revision])
export const PreviewSubscriptionWorkflow = (
  id: string,
  revision: string,
  subscriptionIds?: string[],
) =>
  invokeBridge<WorkflowPreview>('PreviewSubscriptionWorkflow', [{ id, revision, subscriptionIds }])
export const StartSubscriptionWorkflow = (token: string, requestId: string) =>
  invokeBridge<string>('StartSubscriptionWorkflow', [token, requestId])
export const ConfirmWebSubscriptionWorkflow = (token: string) =>
  invokeBridge<boolean>('ConfirmWebSubscriptionWorkflow', [token])
export const GetSubscriptionWorkflowResult = (id: string) =>
  invokeBridge<WorkflowResult>('GetSubscriptionWorkflowResult', [id])

export type ProbeKind = 'connect' | 'udp' | 'download'
export type ProbeOptions = {
  targets: ({ id: string; label: string } & Partial<Record<ProbeKind, string>>)[]
  runtimeRevision?: string
  chain?: string[]
  defaultBytes: number
  maxBytes: number
}
export type ProbeResult = {
  runtimeRevision: string
  proxy: string
  chain: string[]
  target: string
  checkedAt: number
  metrics: {
    kind: ProbeKind
    state: string
    reason?: string
    bytes?: number
    bytesPerSecond?: number
    elapsedMs: number
    firstByteMs?: number
    attempts?: number
    replies?: number
  }[]
}
export const GetProbeOptions = (proxy: string) =>
  invokeBridge<ProbeOptions>('GetProbeOptions', [proxy])
export const StartNodeProbe = (input: {
  requestId: string
  proxy: string
  targetSetId: string
  runtimeRevision: string
  tests: ProbeKind[]
  maxBytes: number
}) => invokeBridge<string>('StartNodeProbe', [input])
export const GetNodeProbeResult = (id: string) =>
  invokeBridge<ProbeResult | null>('GetNodeProbeResult', [id])

export interface CoreRelease {
  version: string
  sha: string
  name: string
  uploader: string
}
export interface CoreImage {
  id: string
  version: string
  digest: string
}
export interface UpgradeStatus {
  recovery?: {
    phase: string
    originalPid: number
    oldDigest: string
    newDigest: string
    filesRestored: boolean
    restartRequired: boolean
  }
  branch: string
  expected: string
  version: string
  candidate: CoreImage
  previous: CoreImage
  running: boolean
  pid: number
  hasConfig: boolean
  blocked?: string
  result?: {
    phase: string
    pid: number
    filesRestored: boolean
    coreRestarted: boolean
    restartRequired: boolean
    at: number
  }
}
export type UpgradeAction = 'PrepareCoreUpgrade' | 'ApplyCoreUpgrade' | 'RollbackCoreUpgrade'
export const GetCoreRelease = (branch: string, proxy: string) =>
  invokeBridge<CoreRelease>('GetCoreRelease', [{ branch, proxy }])
export const GetCoreUpgradeStatus = (branch: string) =>
  invokeBridge<UpgradeStatus>('GetCoreUpgradeStatus', [{ branch }])
export const startUpgrade = (
  method: UpgradeAction,
  params: {
    branch: string
    requestId: string
    expected: string
    candidateId?: string
    release?: CoreRelease
    proxy?: string
    confirmed?: boolean
  },
) => invokeBridge<string>(method, [params])
