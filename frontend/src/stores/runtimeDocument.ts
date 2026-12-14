import { generateInbounds } from '@/utils/inbounds'

// Runtime controls are a narrow edit of the installed JSON. Regenerating a
// profile here would pull in pending sources, resolver rules and plugin edits.
export function patchRuntimeDocument(raw: string, before: App.Profile, after: App.Profile) {
  const config: Recordable = JSON.parse(raw)
  const inbounds: Recordable[] = config.inbounds ?? []
  const original = new Map(before.inbounds.map((item) => [item.tag, item]))
  for (const next of after.inbounds) {
    const previous = original.get(next.tag)
    if (JSON.stringify(previous) === JSON.stringify(next)) continue
    const index = inbounds.findIndex((item) => item.type === next.type && item.tag === next.tag)
    if (!next.enable) {
      if (index >= 0) inbounds.splice(index, 1)
      continue
    }
    const encoded: Recordable | undefined = generateInbounds([next])[0]
    if (!encoded) throw new Error('Unsupported inbound')
    const installed = inbounds[index]
    if (!installed) {
      inbounds.push(encoded)
      continue
    }
    const baseline: Recordable | undefined = previous && generateInbounds([previous])[0]
    for (const key of ['listen', 'listen_port', 'stack', 'interface_name']) {
      if (baseline?.[key] !== encoded[key]) installed[key] = encoded[key]
    }
  }
  config.inbounds = inbounds
  for (const key of ['default_interface', 'auto_detect_interface'] as const) {
    if (before.route[key] === after.route[key]) continue
    config.route ??= {}
    config.route[key] = after.route[key]
  }
  return config
}
