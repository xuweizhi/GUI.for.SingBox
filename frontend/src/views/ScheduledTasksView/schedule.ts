import { PreviewScheduledTask } from '@/bridge'
import { formatDate, isValidCron } from '@/utils'

export const displayZone = () => Intl.DateTimeFormat().resolvedOptions().timeZone

export async function readSchedule(task: App.ScheduledTask, saved = false) {
  const local = isValidCron(task.cron)
  if (!local.ok || !local.instance) throw new Error(String(local.reason))
  const { backend, zone, times, reason } = await PreviewScheduledTask(task, saved)
  const upcoming = backend ? times : local.instance.nextRuns(20).map((date) => date.getTime())
  if (!upcoming.length) throw new Error('No upcoming schedule')
  return {
    backend,
    zone: backend ? zone : displayZone(),
    reason,
    runs: upcoming.map((time) => formatDate(time, 'YYYY-MM-DD HH:mm:ss')),
  }
}

export function scheduleText(schedule: Awaited<ReturnType<typeof readSchedule>>, label: string) {
  return [
    label,
    ...schedule.runs.map((date, index) => `${(index + 1).toString().padStart(2, '0')}.  ${date}`),
  ].join('\n')
}
