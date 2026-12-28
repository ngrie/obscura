<script setup lang="ts">
import { CircleAlert, CircleCheck, Info, X } from '@lucide/vue'
import { useToast } from '@/composables/useToast'
import { t } from '@/i18n'

const { toasts, dismiss } = useToast()
</script>

<template>
  <div
    class="pointer-events-none fixed inset-x-0 bottom-4 z-[60] flex flex-col items-center gap-2 px-4"
    aria-live="polite"
  >
    <TransitionGroup
      enter-active-class="transition duration-200 ease-out"
      enter-from-class="translate-y-2 opacity-0"
      leave-active-class="transition duration-150 ease-in"
      leave-to-class="opacity-0"
    >
      <div
        v-for="toast in toasts"
        :key="toast.id"
        role="status"
        class="pointer-events-auto flex max-w-md items-start gap-3 rounded-lg border bg-popover/95 px-4 py-3 text-sm shadow-xl shadow-black/40 backdrop-blur"
      >
        <CircleAlert
          v-if="toast.tone === 'error'"
          class="mt-0.5 size-4 shrink-0 text-destructive"
        />
        <CircleCheck
          v-else-if="toast.tone === 'success'"
          class="mt-0.5 size-4 shrink-0 text-primary"
        />
        <Info v-else class="mt-0.5 size-4 shrink-0 text-muted-foreground" />
        <span class="flex-1">{{ toast.message }}</span>
        <button
          class="-mr-1 text-muted-foreground transition-colors hover:text-foreground"
          :aria-label="t('common.close')"
          @click="dismiss(toast.id)"
        >
          <X class="size-4" />
        </button>
      </div>
    </TransitionGroup>
  </div>
</template>
