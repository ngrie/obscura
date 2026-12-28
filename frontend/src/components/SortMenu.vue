<script setup lang="ts">
import { ArrowDownWideNarrow, ArrowUpNarrowWide } from '@lucide/vue'
import { storeToRefs } from 'pinia'
import { computed } from 'vue'
import { Button } from '@/components/ui/button'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuLabel,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu'
import { t } from '@/i18n'
import { useCatalogStore, type SortDir, type SortKey } from '@/stores/catalog'

const catalog = useCatalogStore()
const { sortKey, sortDir } = storeToRefs(catalog)

const labels = computed<Record<SortKey, string>>(() => ({
  date: t('sort.date'),
  title: t('common.title'),
  duration: t('common.duration'),
}))
const dirLabels = computed<Record<SortKey, Record<SortDir, string>>>(() => ({
  date: { desc: t('sort.dateDesc'), asc: t('sort.dateAsc') },
  title: { asc: t('sort.titleAsc'), desc: t('sort.titleDesc') },
  duration: { desc: t('sort.durationDesc'), asc: t('sort.durationAsc') },
}))

const key = computed({
  get: () => sortKey.value,
  set: (v: string) => catalog.setSort(v as SortKey),
})
const dir = computed({
  get: () => sortDir.value,
  set: (v: string) => catalog.setSort(sortKey.value, v as SortDir),
})
</script>

<template>
  <DropdownMenu>
    <DropdownMenuTrigger as-child>
      <Button variant="ghost" size="sm" class="text-muted-foreground hover:text-foreground">
        <ArrowDownWideNarrow v-if="sortDir === 'desc'" />
        <ArrowUpNarrowWide v-else />
        <span>{{ labels[sortKey] }}</span>
        <span class="hidden text-muted-foreground/70 sm:inline"
          >· {{ dirLabels[sortKey][sortDir] }}</span
        >
      </Button>
    </DropdownMenuTrigger>
    <DropdownMenuContent align="end" class="w-52">
      <DropdownMenuLabel>{{ t('sort.by') }}</DropdownMenuLabel>
      <DropdownMenuRadioGroup v-model="key">
        <DropdownMenuRadioItem v-for="(label, k) in labels" :key="k" :value="k">
          {{ label }}
        </DropdownMenuRadioItem>
      </DropdownMenuRadioGroup>
      <DropdownMenuSeparator />
      <DropdownMenuRadioGroup v-model="dir">
        <DropdownMenuRadioItem value="desc">{{ dirLabels[sortKey].desc }}</DropdownMenuRadioItem>
        <DropdownMenuRadioItem value="asc">{{ dirLabels[sortKey].asc }}</DropdownMenuRadioItem>
      </DropdownMenuRadioGroup>
    </DropdownMenuContent>
  </DropdownMenu>
</template>
