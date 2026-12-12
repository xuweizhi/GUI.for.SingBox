import { defineStore } from 'pinia'
import { ref, onScopeDispose, watch } from 'vue'

import router from '@/router'
import {
  WEBUI_TOKEN_STORAGE_KEY,
  buildLoginRedirect,
  isUnauthorizedStatus,
} from '@/utils/webuiAuth'

type AuthStatus = 'idle' | 'checking' | 'authenticated'
const WEBUI_SESSION_ENDPOINT = '/__webui/api/session'

export const useWebuiAuthStore = defineStore('webui-auth', () => {
  const token = ref('')
  const status = ref<AuthStatus>('idle')
  const hydrated = ref(false)
  const bootstrapped = ref(false)
  const lastError = ref('')
  const sessionRevision = ref(0)
  let handlingUnauthorized = false
  let loggingOut = false
  let verificationRevision = 0
  let verificationController: AbortController | undefined
  let pendingVerification: Promise<boolean> | undefined

  const invalidateVerification = () => {
    verificationRevision += 1
    verificationController?.abort()
    verificationController = undefined
    pendingVerification = undefined
  }

  const hydrate = () => {
    if (hydrated.value) return

    try {
      if (localStorage.getItem(WEBUI_TOKEN_STORAGE_KEY)) lastError.value = 'service.migrate'
      localStorage.removeItem(WEBUI_TOKEN_STORAGE_KEY)
    } catch {
      /* Cookie login works without local storage. */
    }
    hydrated.value = true
  }

  const clearToken = () => {
    token.value = ''
    try {
      localStorage.removeItem(WEBUI_TOKEN_STORAGE_KEY)
    } catch {
      /* unavailable */
    }
  }

  const verifyToken = (candidate = '') => {
    invalidateVerification()
    const revision = verificationRevision
    const controller = new AbortController()
    verificationController = controller
    const nextToken = candidate.trim()
    if (nextToken) lastError.value = ''
    status.value = 'checking'
    const verification = (async () => {
      try {
        const response = await fetch(WEBUI_SESSION_ENDPOINT, {
          ...(nextToken
            ? {
                method: 'POST',
                headers: { 'Content-Type': 'application/json' },
                body: JSON.stringify({ token: nextToken }),
              }
            : { method: 'GET' }),
          signal: controller.signal,
        })
        if (revision !== verificationRevision) return false
        if (!response.ok) {
          status.value = 'idle'
          if (isUnauthorizedStatus(response.status)) {
            clearToken()
            if (nextToken) lastError.value = 'auth.invalidToken'
            return false
          }
          if (response.status === 429 || response.status === 409) {
            lastError.value = response.status === 429 ? 'service.cooldown' : 'service.limit'
            return false
          }
          throw new Error(`Unexpected auth status: ${response.status}`)
        }
        clearToken()
        sessionRevision.value++
        handlingUnauthorized = false
        status.value = 'authenticated'
        lastError.value = ''
        return true
      } catch (error) {
        if (revision !== verificationRevision) return false
        status.value = 'idle'
        throw error
      } finally {
        if (revision === verificationRevision) {
          pendingVerification = undefined
          verificationController = undefined
        }
      }
    })()
    pendingVerification = verification
    return verification
  }

  const ensureAuthenticated = async () => {
    hydrate()
    if (status.value === 'authenticated') return true
    return pendingVerification || verifyToken(token.value)
  }

  const handleUnauthorized = async (revision = sessionRevision.value) => {
    const currentPath = router.currentRoute.value.fullPath
    if (
      revision !== sessionRevision.value ||
      loggingOut ||
      handlingUnauthorized ||
      status.value === 'checking' ||
      (status.value !== 'authenticated' && /^\/login(?:[?#]|$)/.test(currentPath))
    )
      return
    handlingUnauthorized = true
    sessionRevision.value++
    invalidateVerification()
    clearToken()
    status.value = 'idle'
    bootstrapped.value = false
    lastError.value = 'auth.invalidToken'

    if (!/^\/login(?:[?#]|$)/.test(currentPath))
      await router.replace(buildLoginRedirect(currentPath))
  }

  if (typeof window !== 'undefined' && window.BroadcastChannel) {
    const channel = new window.BroadcastChannel('gfs-session')
    channel.onmessage = () => {
      if (status.value === 'authenticated') void handleUnauthorized()
    }
    onScopeDispose(() => channel.close())
    watch(
      () => status.value,
      (current, previous) => {
        if (previous === 'authenticated' && current === 'idle') channel.postMessage('signed-out')
      },
    )
  }
  const logout = async () => {
    loggingOut = true
    sessionRevision.value++
    invalidateVerification()
    const revision = verificationRevision
    try {
      await fetch(WEBUI_SESSION_ENDPOINT, { method: 'DELETE' })
    } finally {
      loggingOut = false
      if (revision === verificationRevision) {
        clearToken()
        status.value = 'idle'
        bootstrapped.value = false
        lastError.value = ''
        await router.replace('/login')
      }
    }
  }

  return {
    token,
    status,
    hydrated,
    sessionRevision,
    bootstrapped,
    lastError,
    hydrate,

    clearToken,
    verifyToken,
    ensureAuthenticated,
    handleUnauthorized,
    logout,
  }
})
