import type { SessionEndReason } from '@/api'
import { router } from '@/router'
import { useCatalogStore } from '@/stores/catalog'
import { useJobsStore } from '@/stores/jobs'
import { useVaultStore } from '@/stores/vault'

export type EndReason = SessionEndReason | 'expired' | 'logout'

export function endSession(reason: EndReason) {
  const vault = useVaultStore()
  if (!vault.authenticated && router.currentRoute.value.meta.access !== 'protected') return
  vault.markSignedOut()
  useJobsStore().reset()
  useCatalogStore().reset()
  void router.replace({ name: 'login', query: reason === 'logout' ? {} : { reason } })
}

export function startLibrarySession() {
  const catalog = useCatalogStore()
  const jobs = useJobsStore()
  const vault = useVaultStore()
  let reloadTimer: ReturnType<typeof setTimeout> | undefined
  jobs.configure(
    {
      onItemsAdded: () => {
        clearTimeout(reloadTimer)
        reloadTimer = setTimeout(() => void catalog.load(), 250)
      },
      onSessionEnd: (reason) => endSession(reason),
      onStreamClosed: async () => {
        try {
          const status = await vault.refresh()
          if (!status.authenticated) {
            endSession('expired')
            return false
          }
        } catch {
          // Server unreachable; keep trying.
        }
        return true
      },
    },
    (id) => catalog.byId(id) !== undefined,
  )
  jobs.connect()
  if (!catalog.loaded) void catalog.load()
}
