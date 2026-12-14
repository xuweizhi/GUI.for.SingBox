import sha256 from 'crypto-js/sha256'
import { defineStore } from 'pinia'
import { reactive } from 'vue'

import { FileExists, ReadFile, WriteFile, RemoveFile } from '@/bridge'
import {
  NodeGroupsFilePath,
  SubscribesFilePath,
  RulesetsFilePath,
  PluginsFilePath,
} from '@/constant/app'

import type { ConfigFileWrite } from '@/utils/fileTransaction'

export const revisionOf = (raw?: string) => (raw === undefined ? 'missing' : sha256(raw).toString())

export type ResourceSource = ConfigFileWrite & { revision: string; stage?: string; digest?: string }

// Only absence is an empty resource. Never turn a failed read into permission to overwrite.
export async function readOptionalText(path: string) {
  try {
    return await ReadFile(path)
  } catch (error) {
    if (await FileExists(path)) throw error
    return undefined
  }
}

// Shared by direct saves, related profile writes and node assignments within this Pinia.
export const useResourceVersions = defineStore('resourceVersions', () => {
  let session = 0
  const endSession = () => {
    ++session
  }
  const checkSession = (active: number) => {
    if (active !== session) throw new Error('Session changed')
  }
  const versions = reactive<Record<string, string>>({
    [NodeGroupsFilePath]: 'missing',
    [SubscribesFilePath]: 'missing',
    [RulesetsFilePath]: 'missing',
    [PluginsFilePath]: 'missing',
  })
  const track = (path: string, raw?: string) => {
    if (Object.hasOwn(versions, path)) versions[path] = revisionOf(raw)
  }
  const write = async (path: string, content: string, dependencies?: Record<string, string>) => {
    const active = session
    const result = await WriteFile(path, content, {
      ExpectedSHA256: versions[path],
      ExpectedRevisions: dependencies,
    })
    checkSession(active)
    track(path, content)
    return result
  }

  // The bridge checks both revisions before touching either file and rolls
  // back under the same lock. A lost response must never trigger an undo RPC.
  const saveResource = async (metadata: ConfigFileWrite, source?: ResourceSource) => {
    if (!source) return write(metadata.path, metadata.content)
    const active = session
    const revision = versions[metadata.path]
    if (!revision) throw new Error('Missing metadata revision')
    const result = await WriteFile(source.path, source.content, {
      ExpectedSHA256: source.revision,
      ExpectedRevisions: { [metadata.path]: revision },
      Related: [metadata],
      SourceStage: source.stage,
      SourceDigest: source.digest,
    })
    checkSession(active)
    track(metadata.path, metadata.content)
    return result
  }

  // Commit a subscription and its related caches in one compare-and-write.
  // A profile may also own the transaction when adding its first subscription.
  const commit = async (
    root: ConfigFileWrite,
    revision: string,
    files: ConfigFileWrite[],
    dependencies: Record<string, string> = {},
  ) => {
    const active = session
    const revisions = { ...dependencies }
    const seen = new Set([root.path])
    for (const { path } of files) {
      if (seen.has(path)) throw new Error('Duplicate transaction path: ' + path)
      seen.add(path)
      if (Object.hasOwn(versions, path)) revisions[path] = versions[path]!
      else if (!Object.hasOwn(revisions, path)) throw new Error('Missing cache revision')
    }
    const staged: string[] = []
    const related: (ConfigFileWrite & { stage?: string; digest?: string })[] = [...files]
    const options = { ExpectedSHA256: revision, ExpectedRevisions: revisions, Related: related }
    try {
      const bytes = new TextEncoder().encode(
        JSON.stringify([root.path, root.content, options]),
      ).length
      if (bytes > 16 * 1024 * 1024 - 256) {
        for (const [i, file] of files.entries()) {
          if (Object.hasOwn(versions, file.path)) continue
          const stage = Array.from(crypto.getRandomValues(new Uint8Array(32)), (b) =>
            b.toString(16).padStart(2, '0'),
          ).join('')
          const path = 'data/.subscription-stage/' + stage
          await WriteFile(path, file.content, { ExpectedSHA256: 'missing' })
          staged.push(path)
          checkSession(active)
          related[i] = { path: file.path, content: '', stage, digest: revisionOf(file.content) }
        }
      }
      const result = await WriteFile(root.path, root.content, options)
      checkSession(active)
      for (const file of [root, ...files]) track(file.path, file.content)
      return result
    } finally {
      if (staged.length) await Promise.allSettled(staged.map((path) => RemoveFile(path)))
    }
  }
  const persist = (files: ConfigFileWrite[], dependencies: Record<string, string>) => {
    const root = files.find((f) => f.path === SubscribesFilePath)
    if (!root) throw new Error('Missing subscription metadata')
    return commit(
      root,
      versions[SubscribesFilePath]!,
      files.filter((f) => f !== root),
      dependencies,
    )
  }
  return { versions, track, write, saveResource, persist, commit, endSession }
})

export interface EditorSnapshot {
  metadata: string
  raw: string | undefined
}

// Keep the snapshot the editor actually opened, even if a worker reloads
// the store before Save. A missing empty cache differs from a literal [].
export function nodeEditorReader(sub: App.Subscription) {
  const metadata = useResourceVersions().versions[SubscribesFilePath]!
  const path = sub.path
  return async (): Promise<EditorSnapshot> => {
    const raw = sub.proxies.length ? await ReadFile(path) : await readOptionalText(path)
    return { metadata, raw }
  }
}
