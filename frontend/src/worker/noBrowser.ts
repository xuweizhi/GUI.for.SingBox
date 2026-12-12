function unavailable(): never {
  throw new Error('Browser integration unavailable in the configuration worker')
}
export {
  unavailable as ReadFile,
  unavailable as WriteFile,
  unavailable as useAppSettingsStore,
  unavailable as useNodeGroupsStore,
  unavailable as useSubscribesStore,
  unavailable as useRulesetsStore,
  unavailable as usePluginsStore,
}
