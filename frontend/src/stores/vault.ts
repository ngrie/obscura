import { defineStore } from 'pinia'
import { computed, ref } from 'vue'
import { api, ApiError, type Status } from '@/api'

export const useVaultStore = defineStore('vault', () => {
  const status = ref<Status | null>(null)
  const recoveredDismissed = ref(false)

  const initialized = computed(() => status.value?.initialized ?? false)
  const authenticated = computed(() => status.value?.authenticated ?? false)
  const recovered = computed(() => (status.value?.recovered ?? false) && !recoveredDismissed.value)
  const maxUploadBytes = computed(() => status.value?.max_upload_bytes ?? 0)
  const maxTextBytes = computed(() => status.value?.max_text_bytes ?? 0)
  const minPasswordLength = computed(() => status.value?.min_password_length ?? 8)

  async function refresh() {
    status.value = await api.status()
    return status.value
  }

  async function ensureStatus() {
    return status.value ?? (await refresh())
  }

  async function setup(password: string) {
    status.value = await api.setup(password)
    recoveredDismissed.value = false
  }

  async function login(password: string) {
    status.value = await api.login(password)
    recoveredDismissed.value = false
  }

  async function logout() {
    try {
      await api.logout()
    } catch (err) {
      // An expired session is already logged out.
      if (!(err instanceof ApiError && err.status === 401)) throw err
    }
  }

  async function lock() {
    try {
      await api.lock()
    } catch (err) {
      if (!(err instanceof ApiError && err.status === 401)) throw err
    }
  }

  async function changePassword(currentPassword: string, newPassword: string) {
    await api.changePassword(currentPassword, newPassword)
  }

  function markSignedOut() {
    if (status.value) status.value = { ...status.value, authenticated: false, recovered: false }
  }

  function dismissRecovered() {
    recoveredDismissed.value = true
  }

  return {
    status,
    initialized,
    authenticated,
    recovered,
    maxUploadBytes,
    maxTextBytes,
    minPasswordLength,
    refresh,
    ensureStatus,
    setup,
    login,
    logout,
    lock,
    changePassword,
    markSignedOut,
    dismissRecovered,
  }
})
