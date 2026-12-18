declare global {
  namespace App {
    type OS = 'windows' | 'linux' | 'darwin'
    type Lang = 'en' | 'zh'
    type Theme = 'auto' | 'light' | 'dark'
    type Color = 'default' | 'indigo' | 'cyan' | 'green' | 'purple' | 'rose' | 'amber' | 'custom'
    type UiStyle = 'modern' | 'glass' | 'minimal' | 'cyber'
    type NavLayout = 'sidebar' | 'topnav'
    type UiDensity = 'comfortable' | 'compact'
    type View = 'grid' | 'list'
    type RequestProxyMode = 'global' | 'none' | 'system' | 'kernel' | 'custom'
    type Branch = 'main' | 'alpha'
    type ControllerCloseMode = 'all' | 'button'
    type PluginTrigger =
      | 'on::enabled'
      | 'on::disabled'
      | 'on::manual'
      | 'on::subscribe'
      | 'on::generate'
      | 'on::startup'
      | 'on::shutdown'
      | 'on::ready'
      | 'on::reload'
      | 'on::core::started'
      | 'on::core::stopped'
      | 'on::before::core::start'
      | 'on::before::core::stop'
    type PluginTriggerEvent =
      | 'onEnabled'
      | 'onDisabled'
      | 'onDispose'
      | 'onInstall'
      | 'onUninstall'
      | 'onRun'
      | 'onSubscribe'
      | 'onGenerate'
      | 'onStartup'
      | 'onShutdown'
      | 'onReady'
      | 'onReload'
      | 'onTask'
      | 'onConfigure'
      | 'onCoreStarted'
      | 'onCoreStopped'
      | 'onBeforeCoreStart'
      | 'onBeforeCoreStop'
    type ScheduledTasksType =
      | 'update::subscription'
      | 'update::ruleset'
      | 'update::plugin'
      | 'update::all::subscription'
      | 'update::all::subscription::sync-outbound-refs'
      | 'update::all::ruleset'
      | 'update::all::plugin'
      | 'run::plugin'
      | 'run::script'
    type RequestMethod = 'GET' | 'POST' | 'DELETE' | 'PUT' | 'HEAD' | 'PATCH'

    type LogLevel = 'trace' | 'debug' | 'info' | 'warn' | 'error' | 'fatal' | 'panic'
    type ClashMode = 'global' | 'rule' | 'direct'
    type InboundType = 'direct' | 'mixed' | 'socks' | 'http' | 'tun'
    type InboundListen = {
      listen: string
      listen_port: number
      tcp_fast_open: boolean
      tcp_multi_path: boolean
      udp_fragment: boolean
    }
    type OutboundType = 'direct' | 'block' | 'selector' | 'urltest'
    type TunDNSMode = 'disabled' | 'native' | 'hijack'
    type TunStack = 'system' | 'gvisor' | 'mixed'
    type Network = 'tcp' | 'udp'
    type RuleSetType = 'inline' | 'local' | 'remote'
    type RuleSetFormat = 'source' | 'binary'
    type RuleType =
      | 'inbound'
      | 'network'
      | 'protocol'
      | 'domain'
      | 'domain_suffix'
      | 'domain_keyword'
      | 'domain_regex'
      | 'source_ip_cidr'
      | 'ip_cidr'
      | 'ip_is_private'
      | 'source_port'
      | 'source_port_range'
      | 'port'
      | 'port_range'
      | 'process_name'
      | 'process_path'
      | 'process_path_regex'
      | 'clash_mode'
      | 'rule_set'
      | 'ip_accept_any'
      | 'outbound'
      | 'inline'
      | 'InsertionPoint'
    type Strategy = 'default' | 'prefer_ipv4' | 'prefer_ipv6' | 'ipv4_only' | 'ipv6_only'
    type DnsServer =
      | 'local'
      | 'hosts'
      | 'tcp'
      | 'udp'
      | 'tls'
      | 'quic'
      | 'https'
      | 'h3'
      | 'dhcp'
      | 'fakeip'
      | 'tailscale'
    type RuleAction = 'route' | 'route-options' | 'reject' | 'hijack-dns' | 'sniff' | 'resolve'
    type DnsRuleAction = 'route' | 'route-options' | 'reject' | 'predefined'
    type RuleActionReject = 'default' | 'drop' | 'reply'
    type Sniffer =
      | 'http'
      | 'tls'
      | 'quic'
      | 'stun'
      | 'dns'
      | 'bittorrent'
      | 'dtls'
      | 'ssh'
      | 'rdp'
      | 'ntp'
    type MixinPriority = 'mixin' | 'gui'

    interface AppEnv {
      appName: string
      appVersion: string
      basePath: string
      os: OS
      arch: string
      isPrivileged: boolean
      runtimeMode: 'webui'
    }

    interface Menu {
      label: string
      handler?: (...args: any) => void
      disabled?: boolean
      separator?: boolean
      children?: Menu[]
    }

    type CustomFontPreset = {
      id: string
      label: string
      fontFamily: string
      stylesheetUrl?: string
    }

    type AppSettings = {
      lang: Lang | string
      theme: Theme
      uiStyle: UiStyle
      navLayout: NavLayout
      uiDensity: UiDensity
      color: Color
      primaryColor: string
      secondaryColor: string
      fontFamily: string
      fontSize: number
      customFontPresets: CustomFontPreset[]
      nodeGroupsView: View
      profilesView: View
      profileEditorMode?: 'simple' | 'advanced'
      subscribesView: View
      rulesetsView: View
      pluginsView: View
      scheduledtasksView: View
      requestProxyMode: RequestProxyMode
      customProxy: string
      autoStartKernel: boolean
      autoRestartKernel: boolean
      userAgent: string
      nodePreferences: { favorites: string[]; recent: string[] }
      connections: {
        visibility: Record<string, boolean>
        order: string[]
      }
      log: {
        retentionDays: number
      }
      kernel: {
        realMemoryUsage: boolean
        branch: Branch
        profile: string
        autoClose: boolean
        unAvailable: boolean
        cardMode: boolean
        cardColumns: number
        sortByDelay: boolean
        testUrl: string
        testTimeout: number
        concurrencyLimit: number
        controllerCloseMode: ControllerCloseMode
        controllerSensitivity: number
        main: {
          env: Recordable
          args: string[]
        }
        alpha: {
          env: Recordable
          args: string[]
        }
      }
      plugins: {
        sources: { enable: boolean; name: string; url: string }[]
      }
      pluginSettings: Record<string, Record<string, any>>
      githubApiToken: string
      githubDownloadAcceleration: boolean
      githubDownloadMirror: string
      navigationVersion?: number
      pages: string[]
    }

    interface PluginConfiguration {
      id: string
      title: string
      description: string
      key: string
      component:
        | 'CheckBox'
        | 'CodeEditor'
        | 'CodeViewer'
        | 'Input'
        | 'InputList'
        | 'KeyValueEditor'
        | 'Radio'
        | 'Select'
        | 'MultipleSelect'
        | 'Switch'
        | 'ColorPicker'
        | ''
      value: any
      options: any[]
    }

    interface Plugin {
      id: string
      version: string
      name: string
      description: string
      type: 'Http' | 'File'
      url: string
      path: string
      // Only an unmodified, application-created HTTP cache can be reclaimed.
      managedDigest?: string
      triggers: PluginTrigger[]
      tags: string[]
      hasUI: boolean
      group: string
      menus: Record<string, string>
      context: {
        profiles: Recordable
        subscriptions: Recordable
        rulesets: Recordable
        plugins: Recordable
        scheduledtasks: Recordable
      }
      configuration: PluginConfiguration[]
      disabled: boolean
      status: number // 0: Normal 1: Running 2: Stopped
      // Not Config
      updating?: boolean
      loading?: boolean
      running?: boolean
    }

    interface ScheduledTask {
      id: string
      name: string
      type: ScheduledTasksType
      subscriptions: string[]
      rulesets: string[]
      plugins: string[]
      script: string
      cron: string
      notification: boolean
      disabled: boolean
      lastTime: number
    }

    interface SubscriptionDiff {
      version: string
      versionChanged?: boolean
      added: string[]
      removed: string[]
      renamed: string[]
      changed: string[]
      alsoRenamed: string[]
      dns: boolean
      reordered: boolean
    }
    interface Subscription {
      lastDiff?: SubscriptionDiff
      updatePolicy?: 'inherit' | 'save' | 'apply' | 'apply-test'
      id: string
      name: string
      upload: number
      download: number
      total: number
      expire: number
      announcement?: string
      announcementAt?: number
      usageSnapshotFields?: string[]
      usageFields?: string[]
      usageUpdatedAt?: number
      updateTime: number
      type: 'Http' | 'File' | 'Manual'
      url: string
      website: string
      decryptPassword: string
      path: string
      include: string
      exclude: string
      includeProtocol: string
      excludeProtocol: string
      proxyPrefix: string
      requestProxyMode: RequestProxyMode
      customProxy: string
      disabled: boolean
      inSecure: boolean
      preferOutboundDns?: boolean
      outboundDns?: string[]
      importedDns?: { servers: Recordable[]; resolver?: string }
      proxies: { id: string; tag: string; type: string; kind?: 'endpoint' }[]
      requestMethod: RequestMethod
      requestTimeout: number
      header: {
        request: Recordable
        response: Recordable
      }
      script: string
      // Not Config
      updating?: boolean
    }

    interface RuleSet {
      id: string
      name: string
      updateTime: number
      disabled: boolean
      type: 'Http' | 'File' | 'Manual'
      format: RuleSetFormat
      path: string
      url: string
      count: number
      // Not Config
      updating?: boolean
    }

    interface RulesetHub {
      geosite: string
      geoip: string
      list: { name: string; type: 'geosite' | 'geoip'; description: string; count: number }[]
    }

    interface Log {
      disabled: boolean
      level: LogLevel
      output: string
      timestamp: boolean
    }

    interface Experimental {
      clash_api: {
        external_controller: string
        external_ui: string
        external_ui_download_url: string
        external_ui_download_detour: string
        secret: string
        default_mode: string
        access_control_allow_origin: string[]
        access_control_allow_private_network: boolean
      }
      cache_file: {
        enabled: boolean
        path: string
        cache_id: string
        store_fakeip: boolean
        store_dns: boolean
        store_rdrc?: boolean
        rdrc_timeout?: string
      }
    }

    interface Proxy {
      id: string
      type: string | 'NodeGroup'
      tag: string
    }

    type NodeGroupMode = 'manual' | 'filter'
    type NodeGroupSourceScope = 'all' | 'selected'
    type NodeGroupMatchField = 'all' | 'name' | 'protocol' | 'subscription'
    type NodeGroupOutletBehavior = 'manual' | 'auto'

    interface NodeGroupMember {
      subscription_id: string
      node_id: string
      last_known_tag: string
    }

    interface NodeGroup {
      id: string
      name: string
      icon: string
      mode: NodeGroupMode
      members: NodeGroupMember[]
      pinned_members?: NodeGroupMember[]
      excluded_members?: NodeGroupMember[]
      source_scope: NodeGroupSourceScope
      subscription_ids: string[]
      match_field?: NodeGroupMatchField
      include: string
      exclude: string
      max_nodes: number
      // Optional default pre-proxy node group ID (reusable across profiles).
      pre_proxy_group_id?: string
      // Selection mode for the synthesized/reused pre-proxy strategy: manual (selector) or auto (urltest).
      pre_proxy_behavior?: NodeGroupOutletBehavior
    }

    interface ProfileRuleSet {
      // Original local path retained when a raw rule-set has no GUI resource ID.
      native_path?: string
      id: string
      type: RuleSetType
      tag: string
      // inline
      rules: string
      // local
      path: string
      // remote
      url: string
      download_detour: string
      update_interval: string
      // local or remote
      format: RuleSetFormat
    }

    interface Inbound {
      native?: Recordable
      id: string
      type: InboundType
      tag: string
      enable: boolean
      direct?: {
        listen: InboundListen
        network: Network | ''
      }
      mixed?: {
        listen: InboundListen
        users: string[]
      }
      socks?: {
        listen: InboundListen
        users: string[]
      }
      http?: {
        listen: InboundListen
        users: string[]
      }
      tun?: {
        dns_mode?: TunDNSMode
        interface_name: string
        address: string[]
        mtu: number
        auto_route: boolean
        strict_route: boolean
        route_address: string[]
        route_exclude_address: string[]
        endpoint_independent_nat: boolean
        stack: TunStack
      }
    }

    type OutboundRole = 'proxy' | 'auto' | 'direct' | 'block' | 'fallback' | 'global' | 'custom'

    interface Outbound {
      id: string
      tag: string
      type: OutboundType
      // GUI semantic role. Optional for compatibility with profiles created by older versions.
      role?: OutboundRole
      outbounds: Proxy[]
      url: string
      interval: string
      tolerance: number
      interrupt_exist_connections: boolean
      // gui
      include: string
      exclude: string
      icon: string
      hidden: boolean
      // GUI-only marker for visible strategy outbounds created from a node-group outlet shortcut.
      source_node_group?: string
      source_node_group_role?: 'outlet' | 'pre_proxy'
      // Stable strategy ID used to dial the members through an upstream group.
      pre_proxy?: string
      // When true, `pre_proxy` replaces member node groups' default pre-proxy instead of stacking on top.
      pre_proxy_override?: boolean
      // Additional native strategy fields retained by the JSON editor.
      native?: Recordable
    }

    type ManagedRuleKey =
      | 'tun-sniff'
      | 'hijack-dns'
      | 'clash-direct'
      | 'clash-global'
      | 'icmp-direct'
      | 'quic-block'
      | 'ads-block'
      | 'private-geosite'
      | 'private-geoip'

    interface Rule {
      id: string
      type: RuleType
      enable: boolean
      payload: string
      invert: boolean
      action: RuleAction
      // action = route
      outbound: string
      // action = sniff
      sniffer: string[]
      // action = resolve
      strategy: Strategy
      server: string
      // GUI-only association for a domain routing rule, independent of resolve.server.
      service_dns_server_id?: string
      // Optional GUI marker identifying managed system/template rules for simplified view folding.
      managed_key?: ManagedRuleKey
      preset_rule?: { ruleset: string; outbound: string }
    }

    interface QuickRuleLists {
      direct: string[]
      proxy: string[]
      block: string[]
    }

    interface Route {
      rules: Rule[]
      rule_set: ProfileRuleSet[]
      final: string
      auto_detect_interface: boolean
      default_interface: string
      find_process: boolean
      default_domain_resolver: {
        server: string
        client_subnet: string
      }
      // Simplified per-profile quick allow/proxy/block entries compiled at InsertionPoint.
      quick_rules?: QuickRuleLists
    }

    interface DnsServerConfig {
      id: string
      tag: string
      type: DnsServer
      // [local,tcp,udp,tls,quic,https/h3,dhcp]
      detour: string
      domain_resolver: string
      // hosts
      hosts_path: string[]
      predefined: Recordable
      // [tcp,udp,tls,quic/https,h3]
      server: string
      server_port: string
      // [https,h3]
      path: string
      // dhcp
      interface: string
      // fakeip
      inet4_range: string
      inet6_range: string
    }

    interface DnsRule {
      id: string
      type: RuleType
      enable: boolean
      payload: string
      action: DnsRuleAction
      invert: boolean
      // route
      server: string
      strategy: Strategy
      // route/route-options
      disable_cache: boolean
      client_subnet: string
    }

    type DnsPreset = 'smart' | 'fakeip' | 'custom'
    type ProfilePreset = 'bypass-cn' | 'proxy-list' | 'global' | 'minimal'

    interface Dns {
      servers: DnsServerConfig[]
      rules: DnsRule[]
      disable_cache: boolean
      disable_expire: boolean
      independent_cache: boolean
      client_subnet: string
      final: string
      strategy: Strategy
      preset?: DnsPreset
    }

    interface Mixin {
      priority: MixinPriority
      format: 'json' | 'yaml'
      config: string
    }

    interface Script {
      code: string
    }

    interface Profile {
      id: string
      name: string
      // GUI-only routing preset marker for the simplified editor.
      preset?: ProfilePreset
      // GUI-only pointer to the selector opened by the home proxy-node picker.
      primary_proxy_outbound?: string
      // Native entries retained when editing/importing a generated core configuration.
      native?: { outbounds?: Recordable[]; endpoints?: Recordable[]; dnsServers?: Recordable[] }
      log: Log
      experimental: Experimental
      inbounds: Inbound[]
      outbounds: Outbound[]
      route: Route
      dns: Dns
      mixin: Mixin
      script: Script
    }
    interface CustomActionApi {
      h: typeof import('vue').h
      ref: typeof import('vue').ref
    }

    type CustomActionProps = Recordable
    type CustomActionSlot = import('vue').VNode | string | number | boolean
    type CustomActionSlots = Recordable<
      ((api: CustomActionApi) => CustomActionSlot) | CustomActionSlot
    >

    interface CustomAction<P = CustomActionProps, S = CustomActionSlots> {
      id?: string
      component: string
      componentProps?: P | ((api: CustomActionApi) => P)
      componentSlots?: S | ((api: CustomActionApi) => S)
    }

    type CustomActionFn = ((api: CustomActionApi) => CustomAction) & {
      id?: string
    }
  }

  type IProfile = App.Profile
}

export type AppEnv = App.AppEnv
export type Menu = App.Menu
export type CustomFontPreset = App.CustomFontPreset
export type AppSettings = App.AppSettings
export type PluginConfiguration = App.PluginConfiguration
export type Plugin = App.Plugin
export type ScheduledTask = App.ScheduledTask
export type Subscription = App.Subscription
export type RuleSet = App.RuleSet
export type Profile = App.Profile
export type CustomActionApi = App.CustomActionApi
export type CustomAction<P = App.CustomActionProps, S = App.CustomActionSlots> = App.CustomAction<
  P,
  S
>
export type CustomActionFn = App.CustomActionFn
