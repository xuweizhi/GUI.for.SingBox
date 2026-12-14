import { type RouteRecordRaw } from 'vue-router'

import LoginView from '@/views/LoginView/index.vue'

const profileStep = (value: unknown) => {
  const step = typeof value === 'string' ? Number(value) : NaN
  return Number.isInteger(step) && step >= 1 && step <= 6 ? step : 1
}

const routes: RouteRecordRaw[] = [
  {
    path: '/login',
    name: 'Login',
    component: LoginView,
    meta: {
      name: 'auth.title',
      public: true,
      hidden: true,
    },
  },
  {
    path: '/',
    name: 'Overview',
    component: () => import('@/views/HomeView/index.vue'),
    meta: {
      name: 'router.overview',
      layout: 'fill',
      hidden: false,
      icon: 'overview',
      group: 'control',
    },
  },
  {
    path: '/groups',
    name: 'PolicyGroups',
    redirect: { path: '/', query: { tab: 'groups' } },
    meta: { name: 'home.overview.tabGroups', icon: 'link', group: 'control' },
  },
  {
    path: '/connections',
    name: 'Connections',
    redirect: { path: '/', query: { tab: 'connections' } },
    meta: { name: 'home.overview.tabConnections', icon: 'connections', group: 'control' },
  },
  {
    path: '/logs',
    name: 'Logs',
    redirect: { path: '/', query: { tab: 'logs' } },
    meta: { name: 'home.overview.tabLogs', icon: 'log', group: 'control' },
  },
  {
    path: '/statistics',
    name: 'Statistics',
    component: () => import('@/views/StatisticsView/index.vue'),
    meta: { name: 'router.statistics', icon: 'statistics', group: 'control' },
  },
  {
    path: '/netcheck',
    name: 'NetCheck',
    component: () => import('@/views/NetCheckView/index.vue'),
    meta: {
      name: 'router.netcheck',
      icon: 'speedTest',
      group: 'control',
    },
  },
  {
    path: '/profiles',
    name: 'Profiles',
    component: () => import('@/views/ProfilesView/index.vue'),
    meta: {
      name: 'router.profiles',
      icon: 'profiles',
      group: 'config',
    },
  },
  {
    path: '/profiles/new',
    name: 'NewProfile',
    props: (route) => ({ step: profileStep(route.query.step) }),
    component: () => import('@/views/ProfilesView/components/ProfileForm.vue'),
    meta: { name: 'router.profiles', hidden: true, layout: 'fill', fluid: true },
  },
  {
    path: '/profiles/:id/edit',
    name: 'EditProfile',
    component: () => import('@/views/ProfilesView/components/ProfileForm.vue'),
    props: (route) => ({ id: String(route.params.id), step: profileStep(route.query.step) }),
    meta: { name: 'router.profiles', hidden: true, layout: 'fill', fluid: true },
  },
  {
    path: '/subscriptions',
    name: 'Subscriptions',
    component: () => import('@/views/SubscribesView/index.vue'),
    meta: {
      name: 'router.subscriptions',
      icon: 'subscriptions',
      group: 'config',
    },
  },
  {
    path: '/node-groups',
    name: 'NodeGroups',
    component: () => import('@/views/NodeGroupsView/index.vue'),
    meta: {
      name: 'router.nodeGroups',
      icon: 'folder',
      group: 'config',
    },
  },
  {
    path: '/rulesets',
    name: 'Rulesets',
    component: () => import('@/views/RulesetsView/index.vue'),
    meta: {
      name: 'router.rulesets',
      icon: 'rulesets',
      group: 'config',
    },
  },
  {
    path: '/plugins',
    name: 'Plugins',
    component: () => import('@/views/PluginsView/index.vue'),
    meta: {
      name: 'router.plugins',
      icon: 'plugins',
      group: 'system',
    },
  },
  {
    path: '/scheduledtasks',
    name: 'ScheduledTasks',
    component: () => import('@/views/ScheduledTasksView/index.vue'),
    meta: {
      name: 'router.scheduledtasks',
      icon: 'scheduledTasks',
      group: 'system',
    },
  },
  {
    path: '/settings',
    name: 'Settings',
    component: () => import('@/views/SettingsView/index.vue'),
    meta: {
      name: 'router.settings',
      icon: 'settings2',
      group: 'system',
      hidden: false,
    },
  },
  {
    path: '/:pathMatch(.*)*',
    redirect: '/',
    meta: {
      hidden: true,
    },
  },
]

export default routes
