<script setup lang="ts">
import { File, FileText, Film, Image, ImagePlay } from '@lucide/vue'
import type { Kind } from '@/api'

defineProps<{ kind: Kind | null }>()
</script>

<template>
  <Film v-if="kind === 'video'" />
  <ImagePlay v-else-if="kind === 'gif'" />
  <Image v-else-if="kind === 'image'" />
  <FileText v-else-if="kind === 'text'" />
  <File v-else />
</template>
