<script setup lang="ts">
import { X } from '@lucide/vue'
import { storeToRefs } from 'pinia'

import { t } from '@/i18n'
import { useCatalogStore } from '@/stores/catalog'

const catalog = useCatalogStore()
const { kind, query, activeTagFilters, isFiltering } = storeToRefs(catalog)
</script>

<template>
  <div
    v-if="isFiltering"
    class="flex flex-wrap items-center gap-2"
    :aria-label="t('filter.active')"
  >
    <button
      v-if="query.trim()"
      class="chip"
      data-testid="chip-query"
      :aria-label="t('filter.removeSearch', { query: query.trim() })"
      @click="query = ''"
    >
      <span class="text-primary/70">{{ t('filter.search') }}</span> {{ query.trim() }}
      <X class="size-3.5 opacity-70" />
    </button>
    <button
      v-if="kind !== 'all'"
      class="chip"
      data-testid="chip-kind"
      :aria-label="t('filter.removeKind', { kind: t(`kindPlural.${kind}`) })"
      @click="kind = 'all'"
    >
      {{ t(`kindPlural.${kind}`) }}
      <X class="size-3.5 opacity-70" />
    </button>
    <button
      v-for="f in activeTagFilters"
      :key="`${f.key}\u0000${f.value}`"
      class="chip"
      data-testid="chip-tag"
      :aria-label="t('filter.removeTag', { key: f.key, value: f.value })"
      @click="catalog.setTag(f.key, f.value, false)"
    >
      <span class="text-primary/70">{{ f.key }}:</span> {{ f.value }}
      <X class="size-3.5 opacity-70" />
    </button>
    <button
      class="px-1 text-xs text-muted-foreground transition-colors hover:text-foreground"
      data-testid="chip-clear"
      @click="catalog.clearFilters()"
    >
      {{ t('filter.clearAll') }}
    </button>
  </div>
</template>

<style scoped>
@reference '@/styles/main.css';

.chip {
  @apply inline-flex max-w-full items-center gap-1.5 rounded-full border border-primary/25 bg-primary/10 py-1 pr-2 pl-3 text-xs text-foreground transition-colors duration-150 hover:border-primary/45 hover:bg-primary/15;
}
</style>
