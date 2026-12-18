/** Start a strategy fixture without references to the template's built-in strategies. */
export const withoutDefaultStrategies = (profile: App.Profile) => {
  profile.outbounds = []
  delete profile.primary_proxy_outbound
  profile.experimental.clash_api.external_ui_download_detour = ''
  profile.route.final = ''
  profile.route.rules = []
  profile.route.rule_set = []
  profile.dns.rules = profile.dns.rules.filter((rule) => rule.type !== 'rule_set')
  for (const server of profile.dns.servers) server.detour = ''
  return profile
}
