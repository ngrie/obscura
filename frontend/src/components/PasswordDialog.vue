<script setup lang="ts">
import { LoaderCircle } from '@lucide/vue'
import { computed, ref, watch } from 'vue'
import { errorText } from '@/api/errors'
import PasswordInput from '@/components/PasswordInput.vue'
import { Button } from '@/components/ui/button'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import { useToast } from '@/composables/useToast'
import { t } from '@/i18n'
import { useVaultStore } from '@/stores/vault'

const open = defineModel<boolean>('open', { required: true })
const vault = useVaultStore()
const toast = useToast()

const current = ref('')
const next = ref('')
const confirm = ref('')
const busy = ref(false)
const error = ref('')

const tooShort = computed(
  () => next.value.length > 0 && next.value.length < vault.minPasswordLength,
)
const mismatch = computed(() => confirm.value.length > 0 && confirm.value !== next.value)
const canSubmit = computed(
  () =>
    !busy.value &&
    current.value !== '' &&
    next.value.length >= vault.minPasswordLength &&
    next.value === confirm.value,
)

watch(open, (isOpen) => {
  if (!isOpen) {
    current.value = next.value = confirm.value = error.value = ''
  }
})

async function submit() {
  if (!canSubmit.value) return
  busy.value = true
  error.value = ''
  try {
    await vault.changePassword(current.value, next.value)
    open.value = false
    toast.success(t('password.changed'))
  } catch (err) {
    error.value = errorText(err, { minPasswordLength: vault.minPasswordLength })
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <Dialog v-model:open="open">
    <DialogContent class="sm:max-w-md">
      <DialogHeader>
        <DialogTitle>{{ t('password.change') }}</DialogTitle>
        <DialogDescription>
          {{ t('password.changeHint') }}
        </DialogDescription>
      </DialogHeader>
      <form class="space-y-3" novalidate @submit.prevent="submit">
        <input
          type="text"
          name="username"
          autocomplete="username"
          value="obscura"
          readonly
          hidden
        />
        <PasswordInput
          v-model="current"
          autocomplete="current-password"
          :placeholder="t('password.current')"
          :aria-label="t('password.current')"
        />
        <PasswordInput
          v-model="next"
          autocomplete="new-password"
          :placeholder="t('password.new')"
          :aria-label="t('password.new')"
          :aria-invalid="tooShort || undefined"
        />
        <PasswordInput
          v-model="confirm"
          autocomplete="new-password"
          :placeholder="t('password.confirmNew')"
          :aria-label="t('password.confirmNew')"
          :aria-invalid="mismatch || undefined"
        />
        <p
          class="text-xs"
          :class="tooShort || mismatch ? 'text-destructive' : 'text-muted-foreground'"
        >
          <template v-if="mismatch">{{ t('password.mismatch') }}</template>
          <template v-else>{{ t('password.minLength', { n: vault.minPasswordLength }) }}</template>
        </p>
        <p v-if="error" role="alert" class="text-sm text-destructive">{{ error }}</p>
        <DialogFooter class="gap-2 pt-2">
          <Button type="button" variant="ghost" @click="open = false">{{
            t('common.cancel')
          }}</Button>
          <Button type="submit" :disabled="!canSubmit">
            <LoaderCircle v-if="busy" class="animate-spin" />
            {{ t('password.change') }}
          </Button>
        </DialogFooter>
      </form>
    </DialogContent>
  </Dialog>
</template>
