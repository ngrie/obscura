<script setup lang="ts">
import { Eye, EyeOff } from '@lucide/vue'
import { ref } from 'vue'
import { cn } from 'cn'
import { t } from '@/i18n'

defineOptions({ inheritAttrs: false })
const model = defineModel<string>({ required: true })
defineProps<{ class?: string }>()
const visible = ref(false)
const input = ref<HTMLInputElement>()
defineExpose({ focus: () => input.value?.focus() })
</script>

<template>
  <div :class="cn('relative', $props.class)">
    <input
      ref="input"
      v-model="model"
      v-bind="$attrs"
      :type="visible ? 'text' : 'password'"
      spellcheck="false"
      autocapitalize="off"
      class="h-11 w-full rounded-lg border border-input bg-white/[0.03] pr-11 pl-4 text-base text-foreground transition-[border-color,box-shadow] outline-none placeholder:text-muted-foreground/70 focus-visible:border-primary/60 focus-visible:ring-3 focus-visible:ring-primary/20 disabled:opacity-60 aria-invalid:border-destructive/70 md:text-sm"
    />
    <button
      type="button"
      class="absolute inset-y-0 right-0 flex w-11 items-center justify-center text-muted-foreground transition-colors hover:text-foreground focus-visible:text-foreground focus-visible:outline-none"
      :aria-label="t(visible ? 'password.hide' : 'password.show')"
      tabindex="-1"
      @click="visible = !visible"
    >
      <EyeOff v-if="visible" class="size-4" />
      <Eye v-else class="size-4" />
    </button>
  </div>
</template>
