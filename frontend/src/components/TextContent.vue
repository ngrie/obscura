<script setup lang="ts">
import { LoaderCircle } from '@lucide/vue'
import { ref, watch } from 'vue'
import { api } from '@/api'

const props = defineProps<{ id: string }>()
const emit = defineEmits<{ error: [] }>()

const text = ref<string>()

watch(
  () => props.id,
  async (id) => {
    text.value = undefined
    try {
      const loaded = await api.textContent(id)
      if (id === props.id) text.value = loaded
    } catch {
      if (id === props.id) emit('error')
    }
  },
  { immediate: true },
)
</script>

<template>
  <div v-if="text === undefined" class="flex h-40 items-center justify-center">
    <LoaderCircle class="size-6 animate-spin text-muted-foreground" />
  </div>
  <pre
    v-else
    tabindex="0"
    class="max-h-[72dvh] scrollbar-thin overflow-y-auto p-4 font-mono text-sm leading-relaxed wrap-anywhere whitespace-pre-wrap outline-none focus-visible:ring-3 focus-visible:ring-ring focus-visible:ring-inset sm:p-6"
    data-testid="text-content"
    >{{ text }}</pre>
</template>
