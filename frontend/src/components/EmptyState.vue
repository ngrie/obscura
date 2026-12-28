<script setup lang="ts">
import { Upload } from '@lucide/vue'
import Logo from '@/components/Logo.vue'
import { Button } from '@/components/ui/button'
import { t } from '@/i18n'

defineEmits<{ upload: [] }>()
</script>

<template>
  <div class="flex flex-col items-center justify-center px-6 py-24 text-center">
    <div class="relative">
      <div class="absolute inset-0 scale-150 rounded-full bg-primary/10 blur-2xl" />
      <Logo :size="72" class="relative text-primary/80" />
    </div>
    <h2 class="mt-8 text-xl font-semibold tracking-tight">{{ t('library.empty') }}</h2>
    <p class="mt-2 max-w-sm text-sm text-muted-foreground">
      {{ t('library.emptyHint') }}
    </p>
    <Button class="mt-8" size="lg" @click="$emit('upload')">
      <Upload />
      {{ t('upload.title') }}
    </Button>
    <p class="mt-3 text-xs text-muted-foreground/70">{{ t('library.emptyDrop') }}</p>
  </div>
</template>
