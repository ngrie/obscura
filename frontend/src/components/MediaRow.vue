<script setup lang="ts">
import { ChevronLeft, ChevronRight } from '@lucide/vue'
import { onMounted, ref } from 'vue'
import type { Item } from '@/api'
import MediaCard from '@/components/MediaCard.vue'
import { useResizeObserver } from '@vueuse/core'
import { t } from '@/i18n'

defineProps<{ title: string; items: Item[] }>()

const scroller = ref<HTMLElement>()
const canLeft = ref(false)
const canRight = ref(false)

function update() {
  const el = scroller.value
  if (!el) return
  canLeft.value = el.scrollLeft > 4
  canRight.value = el.scrollLeft + el.clientWidth < el.scrollWidth - 4
}

function page(dir: -1 | 1) {
  const el = scroller.value
  if (!el) return
  el.scrollBy({ left: dir * el.clientWidth * 0.85, behavior: 'smooth' })
}

useResizeObserver(scroller, update)
onMounted(update)
</script>

<template>
  <section class="group/row relative">
    <h2 class="mb-3 text-base font-semibold tracking-tight text-foreground">{{ title }}</h2>
    <div class="relative">
      <div
        ref="scroller"
        class="-mx-4 scrollbar-none flex snap-x snap-mandatory scroll-px-4 gap-3 overflow-x-auto px-4 pb-1 sm:-mx-6 sm:scroll-px-6 sm:px-6"
        @scroll.passive="update"
      >
        <div
          v-for="item in items"
          :key="item.id"
          class="w-[68%] shrink-0 snap-start sm:w-64 lg:w-72"
        >
          <MediaCard :item="item" />
        </div>
      </div>
      <button
        v-show="canLeft"
        class="absolute top-0 bottom-1 -left-4 hidden w-12 items-center justify-center bg-gradient-to-r from-background to-transparent text-foreground/80 opacity-0 transition-opacity duration-200 group-hover/row:opacity-100 hover:text-foreground sm:-left-6 sm:flex"
        :aria-label="t('library.scrollBack')"
        @click="page(-1)"
      >
        <ChevronLeft class="size-6" />
      </button>
      <button
        v-show="canRight"
        class="absolute top-0 -right-4 bottom-1 hidden w-12 items-center justify-center bg-gradient-to-l from-background to-transparent text-foreground/80 opacity-0 transition-opacity duration-200 group-hover/row:opacity-100 hover:text-foreground sm:-right-6 sm:flex"
        :aria-label="t('library.scrollForward')"
        @click="page(1)"
      >
        <ChevronRight class="size-6" />
      </button>
    </div>
  </section>
</template>
