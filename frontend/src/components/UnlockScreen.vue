<script setup lang="ts">
import { AlertTriangle, ArrowRight, Loader2, LockKeyhole } from '@lucide/vue'
import { computed, nextTick, onMounted, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { errorText } from '@/api/errors'
import Logo from '@/components/Logo.vue'
import PasswordInput from '@/components/PasswordInput.vue'
import { Button } from '@/components/ui/button'
import { t } from '@/i18n'
import { useVaultStore } from '@/stores/vault'

const props = defineProps<{ mode: 'setup' | 'login' }>()

const vault = useVaultStore()
const route = useRoute()
const router = useRouter()

const password = ref('')
const confirm = ref('')
const busy = ref(false)
const opening = ref(false)
const error = ref('')
const passwordInput = ref<InstanceType<typeof PasswordInput>>()

const isSetup = computed(() => props.mode === 'setup')
const reasonText = computed(() => {
  switch (route.query.reason) {
    case 'locked':
      return t('unlock.locked')
    case 'session_ended':
    case 'expired':
      return t('unlock.expired')
    default:
      return ''
  }
})
const tooShort = computed(
  () =>
    isSetup.value && password.value.length > 0 && password.value.length < vault.minPasswordLength,
)
const mismatch = computed(
  () => isSetup.value && confirm.value.length > 0 && confirm.value !== password.value,
)
const canSubmit = computed(() => {
  if (busy.value || opening.value || password.value === '') return false
  if (!isSetup.value) return true
  return password.value.length >= vault.minPasswordLength && confirm.value === password.value
})

onMounted(async () => {
  if (!vault.status) {
    try {
      await vault.refresh()
    } catch (err) {
      error.value = errorText(err)
    }
  }
  await nextTick()
  passwordInput.value?.focus()
})

async function submit() {
  if (!canSubmit.value) return
  busy.value = true
  error.value = ''
  try {
    if (isSetup.value) await vault.setup(password.value)
    else await vault.login(password.value)
  } catch (err) {
    busy.value = false
    error.value = errorText(err, { minPasswordLength: vault.minPasswordLength })
    password.value = isSetup.value ? password.value : ''
    await nextTick()
    passwordInput.value?.focus()
    return
  }
  password.value = ''
  confirm.value = ''
  opening.value = true
  const reduced = window.matchMedia('(prefers-reduced-motion: reduce)').matches
  setTimeout(
    () => {
      const redirect = typeof route.query.redirect === 'string' ? route.query.redirect : '/'
      void router.replace(redirect.startsWith('/') && !redirect.startsWith('//') ? redirect : '/')
    },
    reduced ? 50 : 720,
  )
}
</script>

<template>
  <main
    class="relative flex min-h-dvh flex-col items-center justify-center overflow-hidden bg-black px-6 py-12"
  >
    <div
      class="pointer-events-none absolute top-1/2 left-1/2 size-[28rem] -translate-1/2 rounded-full bg-primary/10 blur-3xl transition-[transform,opacity] duration-700 ease-(--ease-out-soft)"
      :class="opening ? 'scale-[2.6] opacity-100' : 'scale-75 opacity-60'"
      aria-hidden="true"
    />
    <div
      class="relative flex w-full max-w-sm flex-col items-center transition-[opacity,transform] duration-500"
      :class="opening ? 'scale-[1.04] opacity-0 delay-200' : ''"
    >
      <Logo :size="104" :open="opening" class="text-primary" />
      <h1 class="mt-6 text-sm font-light tracking-[0.42em] text-foreground/80 lowercase">
        obscura
      </h1>

      <p v-if="reasonText && !isSetup" class="mt-6 text-sm text-muted-foreground">
        {{ reasonText }}
      </p>

      <form class="mt-10 flex w-full flex-col gap-3" novalidate @submit.prevent="submit">
        <input
          type="text"
          name="username"
          autocomplete="username"
          value="obscura"
          readonly
          hidden
        />
        <template v-if="isSetup">
          <p class="text-center text-sm text-muted-foreground">
            {{ t('unlock.setupIntro') }}
          </p>
          <PasswordInput
            ref="passwordInput"
            v-model="password"
            autocomplete="new-password"
            :placeholder="t('unlock.newPassword')"
            :aria-label="t('unlock.newPassword')"
            :aria-invalid="tooShort || undefined"
            :disabled="busy || opening"
          />
          <PasswordInput
            v-model="confirm"
            autocomplete="new-password"
            :placeholder="t('unlock.confirmPassword')"
            :aria-label="t('unlock.confirmPassword')"
            :aria-invalid="mismatch || undefined"
            :disabled="busy || opening"
          />
          <p
            class="min-h-5 text-xs"
            :class="tooShort || mismatch ? 'text-destructive' : 'text-muted-foreground'"
          >
            <template v-if="mismatch">{{ t('password.mismatch') }}</template>
            <template v-else>{{
              t('password.minLength', { n: vault.minPasswordLength })
            }}</template>
          </p>
          <div
            class="flex gap-3 rounded-lg border border-primary/20 bg-primary/[0.06] p-4 text-left text-xs leading-relaxed text-foreground/85"
          >
            <AlertTriangle class="mt-0.5 size-4 shrink-0 text-primary" />
            <div class="space-y-2">
              <p>
                <strong class="font-semibold text-foreground">{{ t('unlock.noRecovery') }}</strong>
                {{ t('unlock.noRecoveryHint') }}
              </p>
              <i18n-t keypath="unlock.backup" tag="p" scope="global">
                <template #auth><code class="rounded bg-white/5 px-1">auth.json</code></template>
                <template #catalog
                  ><code class="rounded bg-white/5 px-1">catalog.enc</code></template
                >
                <template #media><code class="rounded bg-white/5 px-1">media/</code></template>
                <template #thumbs><code class="rounded bg-white/5 px-1">thumbs/</code></template>
              </i18n-t>
            </div>
          </div>
          <Button type="submit" size="lg" class="mt-2 h-11" :disabled="!canSubmit">
            <Loader2 v-if="busy" class="animate-spin" />
            <LockKeyhole v-else />
            {{ t('unlock.create') }}
          </Button>
        </template>

        <template v-else>
          <div class="relative">
            <PasswordInput
              ref="passwordInput"
              v-model="password"
              autocomplete="current-password"
              :placeholder="t('unlock.password')"
              :aria-label="t('unlock.masterPassword')"
              :aria-invalid="error ? true : undefined"
              :disabled="busy || opening"
              class="[&_input]:pr-22"
            />
            <Button
              type="submit"
              size="icon-sm"
              class="absolute top-1/2 right-11 -translate-y-1/2"
              :disabled="!canSubmit"
              :aria-label="t('unlock.submit')"
            >
              <Loader2 v-if="busy" class="animate-spin" />
              <ArrowRight v-else />
            </Button>
          </div>
        </template>

        <p v-if="error" role="alert" class="text-center text-sm text-destructive">{{ error }}</p>
      </form>
    </div>
  </main>
</template>
