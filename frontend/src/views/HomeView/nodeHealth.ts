import { computed, onScopeDispose, ref, shallowReactive, watch } from 'vue'

import type { CoreApiProxy } from '@/types/kernel'

import { isDelayTestableNode } from './nodeController'
import type { LatencyResult } from './nodeLatencyScheduler'

type Sample = { delay: number; at: number }
const lifetime = 15 * 60_000
export function assessNode(
  proxy: CoreApiProxy,
  sample: Sample | undefined,
  now: number,
  since = 0,
) {
  const history = proxy.history?.at(-1)
  const at = Date.parse(history?.time || '')
  const value = history && at > (sample?.at ?? 0) ? { delay: history.delay, at } : sample
  if (!value) return { status: 'untested' } as const
  if (value.at < since || value.at > now + 60_000 || now - value.at >= lifetime)
    return { status: 'expired' } as const
  return { status: value.delay > 0 ? 'success' : 'failed', ...value } as const
}

export function summarizeHealth(
  names: string[],
  visible: string[],
  proxies: Record<string, CoreApiProxy>,
  busy: Set<string>,
  assess: (proxy: CoreApiProxy) => ReturnType<typeof assessNode>,
) {
  const result = { total: 0, success: 0, failed: 0, expired: 0, untested: 0, busy: 0 }
  const candidates: { name: string; delay: number }[] = []
  const shown = new Set(visible)
  for (const name of new Set(names)) {
    const proxy = proxies[name]
    if (
      !proxy ||
      !isDelayTestableNode(name, proxy) ||
      ['Direct', 'Selector', 'URLTest'].includes(proxy.type) ||
      proxy.all?.length
    )
      continue
    result.total++
    if (busy.has(name)) {
      result.busy++
      continue
    }
    const sample = assess(proxy)
    result[sample.status]++
    if (sample.status === 'success' && shown.has(name))
      candidates.push({ name, delay: sample.delay })
  }
  return { ...result, recommended: candidates.sort((a, b) => a.delay - b.delay).slice(0, 3) }
}

type Runtime = {
  proxies: Record<string, CoreApiProxy>
  pid: number
  running: boolean
  nodeDetours?: ReadonlyMap<string, string>
}
type Measurements = {
  samples: Map<string, Sample>
  context: string
  since: number
  paths: Map<string, string>
  changedAt: Map<string, number>
}

// Follow the actual detour and the live selection at each upstream hop.
function upstreamPaths(runtime: Runtime) {
  const paths = new Map<string, string>()
  const detours = runtime.nodeDetours
  if (!detours) return paths
  for (const [name, first] of detours) {
    const chain = new Set<string>()
    let tag: string | undefined = first
    while (tag && !chain.has(tag)) {
      chain.add(tag)
      tag = detours.get(tag) || runtime.proxies[tag]?.now
    }
    paths.set(name, JSON.stringify([...chain]))
  }
  return paths
}

export function latencyContext(runtime: Runtime, paths = upstreamPaths(runtime)) {
  const { pid, running } = runtime
  return (name: string) => JSON.stringify([pid, running, paths.get(name)])
}

function changedPaths(before: Map<string, string>, after: Map<string, string>) {
  const changed = new Set<string>()
  for (const [name, path] of before) if (after.get(name) !== path) changed.add(name)
  for (const name of after.keys()) if (!before.has(name)) changed.add(name)
  return changed
}
// Share measurements across views, never across independent stores or core sessions.
const measurements = new WeakMap<Runtime, Measurements>()
export function useNodeHealth(
  runtime: Runtime,
  url: () => string,
  reset: (changed?: Set<string>) => void,
) {
  const context = computed(() => JSON.stringify([runtime.pid, runtime.running, url()]))
  const paths = computed(() => upstreamPaths(runtime))
  const state =
    measurements.get(runtime) ??
    shallowReactive({
      samples: shallowReactive(new Map<string, Sample>()),
      context: context.value,
      since: 0,
      paths: paths.value,
      changedAt: shallowReactive(new Map<string, number>()),
    })
  measurements.set(runtime, state)
  const now = ref(Date.now())
  const timer = setInterval(() => {
    now.value = Date.now()
  }, 30_000)
  onScopeDispose(() => clearInterval(timer))
  watch(
    [context, paths],
    ([next, routes], [previous, oldRoutes]) => {
      if (state.context !== next) {
        state.context = next
        state.samples.clear()
        state.changedAt.clear()
        state.since = Date.now()
      } else {
        for (const name of changedPaths(state.paths, routes)) {
          state.samples.delete(name)
          state.changedAt.set(name, Date.now())
        }
      }
      state.paths = routes
      if (previous === undefined) return
      if (next !== previous) reset()
      else if (oldRoutes) {
        const changed = changedPaths(oldRoutes, routes)
        if (changed.size) reset(changed)
      }
    },
    { immediate: true },
  )
  const assess = (proxy: CoreApiProxy) =>
    assessNode(
      proxy,
      state.samples.get(proxy.name),
      now.value,
      state.changedAt.get(proxy.name) ?? state.since,
    )
  return {
    context,
    probeContext: (name: string) => latencyContext(runtime, paths.value)(name),
    record(result: LatencyResult) {
      now.value = Date.now()
      state.samples.set(result.name, { delay: result.ok ? result.delay : 0, at: now.value })
    },
    failed: (name: string) =>
      !!runtime.proxies[name] && assess(runtime.proxies[name]!).status === 'failed',
    summarize: (names: string[], visible: string[], busy: Set<string>) =>
      summarizeHealth(names, visible, runtime.proxies, busy, assess),
  }
}

export function useSavedSearches(profile: () => string) {
  const key = computed(() => 'gfs.nodes.searches.' + profile())
  const saved = ref<string[]>([])
  watch(
    key,
    (k) => {
      try {
        const items: unknown = JSON.parse(window.localStorage.getItem(k) || '[]')
        saved.value = Array.isArray(items)
          ? [
              ...new Set(
                items.filter((x) => typeof x === 'string' && x.trim()).map((x) => x.trim()),
              ),
            ].slice(0, 10)
          : []
      } catch {
        saved.value = []
      }
    },
    { immediate: true },
  )
  function change(query: string, remove = false) {
    const q = query.trim()
    if (!q) return
    const list = saved.value.filter((s) => s !== q)
    saved.value = remove ? list : [q, ...list].slice(0, 10)
    try {
      window.localStorage.setItem(key.value, JSON.stringify(saved.value))
    } catch {
      /* session only */
    }
  }
  return { saved, change }
}
