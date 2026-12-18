import { defaultProfileScript } from '@/constant/defaultProfileScript'
import { generateConfigDocument } from '@/utils/generator'
import { profileUsesSubscription } from '@/utils/nodeGroup'

export interface GenerationInput {
  branch: string
  profile: App.Profile
  groups: App.NodeGroup[]
  subscriptions: App.Subscription[]
  rulesets: App.RuleSet[]
  caches: Record<string, string>
}

// Pure per-request inputs. No Pinia, browser APIs, file access or script execution.
export async function generateForWorker(input: GenerationInput) {
  const { branch, profile, groups, subscriptions, rulesets, caches } = input
  if (profile.script?.code?.trim() !== defaultProfileScript)
    throw new Error('WebUI profile script required')
  const { text, catalog } = await generateConfigDocument(profile, async (config) => config, {
    branch,
    groups: {
      nodeGroups: groups,
      getNodeGroupById: (id) => groups.find((group) => group.id === id),
    },
    subscriptions: {
      subscribes: subscriptions,
      getSubscribeById: (id) => subscriptions.find((sub) => sub.id === id),
    },
    rulesets: { getRulesetById: (id) => rulesets.find((rule) => rule.id === id) },
    readCache: async (path) => {
      if (!Object.hasOwn(caches, path)) throw new Error('Subscription cache not included')
      return caches[path]!
    },
  })
  const dependencies = subscriptions
    .filter((sub) => profileUsesSubscription(profile, sub.id, groups))
    .map((sub) => sub.id)
  return {
    text,
    catalog: {
      ...catalog,
      subscriptionDependencies: dependencies,
      subscriptionVersions: Object.fromEntries(
        subscriptions
          .filter((sub) => sub.lastDiff?.version)
          .map((sub) => [sub.id, sub.lastDiff!.version]),
      ),
    },
    dependencies,
  }
}
