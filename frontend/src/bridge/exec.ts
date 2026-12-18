import * as Bridge from '@/bridge/browser/go/bridge/App'
import { EventsOn, EventsOff } from '@/bridge/browser/runtime/runtime'

import { sampleID } from '@/utils'

export const CoreApplySnapshot = Bridge.CoreApplySnapshot
export const ApplyCoreCandidate = Bridge.ApplyCoreCandidate
export const DiscardSelectionPreview = Bridge.DiscardSelectionPreview

interface ExecOptions {
  Candidate?: { operation: string; catalog: unknown; revisions: Record<string, string> }
  PidFile?: string
  LogFile?: string
  Env?: Record<string, any>
  StopOutputKeyword?: string
  WorkingDirectory?: string
  env?: Record<string, any>
  stopOutputKeyword?: string
}

const mergeExecOptions = (options: ExecOptions) => {
  const mergedExecOpts = {
    Candidate: options.Candidate,
    PidFile: options.PidFile ?? '',
    LogFile: options.LogFile ?? '',
    Env: options.Env ?? options.env ?? {},
    StopOutputKeyword: options.StopOutputKeyword ?? options.stopOutputKeyword ?? '',
    WorkingDirectory: options.WorkingDirectory ?? '',
  }
  return mergedExecOpts
}

export const Exec = async (path: string, args: string[], options: ExecOptions = {}) => {
  const { flag, data } = await Bridge.Exec(path, args, mergeExecOptions(options))
  if (!flag) {
    throw data
  }
  return data
}

export const ExecBackground = async (
  path: string,
  args: string[] = [],
  onOut?: (out: string) => void,
  onEnd?: (out: string) => void,
  options: ExecOptions = {},
) => {
  const outEvent = (onOut && sampleID()) || ''
  const endEvent = (onEnd && sampleID()) || (outEvent && sampleID()) || ''

  if (outEvent) {
    EventsOn(outEvent, onOut!)
  }

  if (endEvent) {
    EventsOn(endEvent, (data: any) => {
      outEvent && EventsOff(outEvent)
      EventsOff(endEvent)
      onEnd?.(data)
    })
  }

  const { flag, data } = await Bridge.ExecBackground(
    path,
    args,
    outEvent,
    endEvent,
    mergeExecOptions(options),
  ).catch((error) => {
    if (outEvent) EventsOff(outEvent)
    if (endEvent) EventsOff(endEvent)
    throw error
  })
  if (!flag) {
    outEvent && EventsOff(outEvent)
    endEvent && EventsOff(endEvent)
    throw data
  }

  return Number(data)
}

export const { FindOwnedCore, StopOwnedCore, ReadCoreLog, CoreStartTime } = Bridge

export const ProcessInfo = async (pid: number) => {
  const { flag, data } = await Bridge.ProcessInfo(pid)
  if (!flag) {
    throw data
  }
  return data
}

export const FindListeningProcess = async (port: number) => {
  const { flag, data } = await Bridge.FindListeningProcess(port)
  if (!flag) {
    throw data
  }
  return Number(data)
}

export const ProcessMemory = async (pid: number) => {
  const { flag, data } = await Bridge.ProcessMemory(pid)
  if (!flag) {
    throw data
  }
  return Number(data)
}

export const KillProcess = async (pid: number, timeout = 10) => {
  const { flag, data } = await Bridge.KillProcess(pid, timeout)
  if (!flag) {
    throw data
  }
  return data
}
