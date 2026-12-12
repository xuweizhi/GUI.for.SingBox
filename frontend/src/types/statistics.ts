export interface StatisticsOptions {
  enabled: boolean
  details: boolean
  days: number
  limitMiB: number
}
export interface StatisticsStatus {
  options: StatisticsOptions
  state: 'off' | 'collecting' | 'waiting' | 'storage' | 'unsupported' | 'offline' | 'unavailable'
  version: string
  last: number
  oldest: number
  bytes: number
}
export interface StatisticsQuery {
  start: number
  end: number
  step: number
}
export interface StatisticsBucket {
  at: number
  samples: number
  seconds: number
  upload: number
  download: number
  peakConnections: number
  connectionSamples: number
  connectionSum: number
  peakMemory: number
  memorySamples: number
  memorySum: number
}
export interface StatisticsReport {
  points: StatisticsBucket[]
  total: StatisticsBucket
  rules: Record<string, number>
  exits: Record<string, number>
  detailed: boolean
  truncated: boolean
  corrupt: boolean
}
