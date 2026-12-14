// Both transports must use the controller of the installed document. The
// selected profile may contain a new address or secret awaiting application.
let active: { external_controller: string; secret: string } | undefined

export const runtimeController = () => active

export function setRuntimeController(config?: Recordable) {
  const controller = config?.experimental?.clash_api
  active = config
    ? {
        external_controller: controller?.external_controller || '127.0.0.1:20123',
        secret: controller?.secret || '',
      }
    : undefined
}
