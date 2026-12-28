<script setup lang="ts">
import { FileText, ImageOff, Maximize2, Play } from '@lucide/vue'
import { ref } from 'vue'
import type { Item } from '@/api'
import KindIcon from '@/components/KindIcon.vue'
import { t } from '@/i18n'
import { cornerLabel, displayTitle } from '@/lib/format'
import { useCatalogStore } from '@/stores/catalog'

defineProps<{ item: Item }>()

const catalog = useCatalogStore()

const state = ref<'loading' | 'loaded' | 'error'>('loading')
</script>

<template>
  <RouterLink
    :to="{ name: 'media', params: { id: item.id } }"
    class="group/card block rounded-lg outline-none focus-visible:ring-3 focus-visible:ring-ring"
    :aria-label="displayTitle(item)"
  >
    <div
      class="relative aspect-video overflow-hidden rounded-lg bg-surface ring-1 ring-white/5 transition-shadow duration-200 ring-inset group-hover/card:shadow-xl group-hover/card:shadow-black/50"
    >
      <div
        v-if="item.kind === 'text'"
        class="absolute inset-0 flex items-center justify-center pb-6 text-muted-foreground/40 transition-opacity duration-200 group-hover/card:opacity-0 group-focus-visible/card:opacity-0 sm:pb-0"
      >
        <FileText class="size-6 sm:size-12" stroke-width="1.25" />
      </div>
      <div v-else-if="state === 'loading'" class="absolute inset-0 animate-pulse bg-white/[0.04]" />
      <div
        v-else-if="state === 'error'"
        class="absolute inset-0 flex items-center justify-center text-muted-foreground/60"
      >
        <ImageOff class="size-6" />
      </div>
      <img
        v-if="item.kind !== 'text'"
        :src="catalog.thumbSrc(item.id)"
        alt=""
        loading="lazy"
        decoding="async"
        draggable="false"
        class="size-full object-cover transition-[opacity,transform] duration-250 ease-out group-hover/card:scale-[1.04]"
        :class="state === 'loaded' ? 'opacity-100' : 'opacity-0'"
        @load="state = 'loaded'"
        @error="state = 'error'"
      />

      <div
        class="absolute inset-0 bg-gradient-to-t from-black/85 via-black/20 to-black/10 opacity-0 transition-opacity duration-200 group-hover/card:opacity-100 group-focus-visible/card:opacity-100"
      />
      <div
        class="absolute inset-0 flex items-center justify-center opacity-0 transition-[opacity,transform] duration-200 group-hover/card:opacity-100 group-focus-visible/card:opacity-100"
      >
        <span
          class="flex size-11 scale-90 items-center justify-center rounded-full bg-black/40 text-white ring-1 ring-white/25 backdrop-blur-sm transition-transform duration-200 group-hover/card:scale-100"
        >
          <Play v-if="item.kind === 'video'" class="size-5 translate-x-px fill-current" />
          <Maximize2 v-else class="size-4.5" />
        </span>
      </div>

      <span
        class="absolute top-2 left-2 inline-flex items-center gap-1 rounded-md bg-black/55 px-1.5 py-0.5 text-[10px] font-medium tracking-wide text-white/85 uppercase backdrop-blur-sm"
      >
        <KindIcon :kind="item.kind" class="size-3" />
        {{ t(`kind.${item.kind}`) }}
      </span>

      <div
        class="absolute inset-x-0 bottom-0 bg-gradient-to-t from-black/80 to-transparent p-2.5 pt-8"
      >
        <span class="line-clamp-2 text-sm leading-snug font-medium text-white drop-shadow">
          {{ displayTitle(item) }}
        </span>
      </div>
      <span
        v-if="cornerLabel(item)"
        class="absolute top-2 right-2 rounded-md bg-black/65 px-1.5 py-0.5 text-[11px] font-medium text-white/90 tabular-nums backdrop-blur-sm"
      >
        {{ cornerLabel(item) }}
      </span>
    </div>
  </RouterLink>
</template>
