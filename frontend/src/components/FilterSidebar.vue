<script setup lang="ts">
import { Check, ChevronDown } from '@lucide/vue'
import { storeToRefs } from 'pinia'
import { ref } from 'vue'
import KindIcon from '@/components/KindIcon.vue'

import { t } from '@/i18n'
import { useCatalogStore, type KindFilter } from '@/stores/catalog'

const catalog = useCatalogStore()
const { kind, kindCounts, facets } = storeToRefs(catalog)

const kinds: KindFilter[] = ['all', 'video', 'image', 'gif', 'text']
const collapsedFacets = ref(new Set<string>())
const expandedFacets = ref(new Set<string>())
const visibleValues = 8

function toggled(set: Set<string>, key: string) {
  const next = new Set(set)
  if (next.has(key)) next.delete(key)
  else next.add(key)
  return next
}

const toggleCollapsed = (key: string) =>
  (collapsedFacets.value = toggled(collapsedFacets.value, key))
const toggleExpanded = (key: string) => (expandedFacets.value = toggled(expandedFacets.value, key))
</script>

<template>
  <nav class="space-y-7 text-sm" :aria-label="t('common.filter')">
    <section>
      <h3
        class="mb-2 px-2 text-[11px] font-semibold tracking-[0.14em] text-muted-foreground uppercase"
      >
        {{ t('common.type') }}
      </h3>
      <ul class="space-y-0.5">
        <li v-for="k in kinds" :key="k">
          <button
            class="flex w-full items-center gap-2.5 rounded-md px-2 py-1.5 text-left transition-colors duration-150"
            :class="
              kind === k
                ? 'bg-primary/12 text-primary'
                : 'text-foreground/80 hover:bg-white/5 hover:text-foreground'
            "
            :aria-pressed="kind === k"
            @click="kind = k"
          >
            <KindIcon v-if="k !== 'all'" :kind="k" class="size-4 opacity-80" />
            <span v-else class="size-4" />
            <span class="flex-1">{{ t(`kindPlural.${k}`) }}</span>
            <span class="text-xs tabular-nums opacity-60">{{ kindCounts[k] }}</span>
          </button>
        </li>
      </ul>
    </section>

    <section v-for="facet in facets" :key="facet.key">
      <button
        class="mb-1.5 flex w-full items-center gap-1 px-2 text-[11px] font-semibold tracking-[0.14em] text-muted-foreground uppercase transition-colors hover:text-foreground"
        :aria-expanded="!collapsedFacets.has(facet.key)"
        @click="toggleCollapsed(facet.key)"
      >
        <span class="flex-1 truncate text-left">{{ facet.key }}</span>
        <ChevronDown
          class="size-3.5 transition-transform duration-200"
          :class="collapsedFacets.has(facet.key) ? '-rotate-90' : ''"
        />
      </button>
      <template v-if="!collapsedFacets.has(facet.key)">
        <ul class="space-y-0.5">
          <li
            v-for="v in expandedFacets.has(facet.key)
              ? facet.values
              : facet.values.slice(0, visibleValues)"
            :key="v.value"
          >
            <button
              class="flex w-full items-center gap-2.5 rounded-md px-2 py-1.5 text-left transition-colors duration-150 disabled:opacity-40"
              :class="
                v.selected
                  ? 'text-primary'
                  : 'text-foreground/80 hover:bg-white/5 hover:text-foreground'
              "
              :disabled="v.count === 0 && !v.selected"
              :aria-pressed="v.selected"
              @click="catalog.toggleTag(facet.key, v.value)"
            >
              <span
                class="flex size-4 shrink-0 items-center justify-center rounded-[5px] border transition-colors"
                :class="
                  v.selected
                    ? 'border-primary bg-primary text-primary-foreground'
                    : 'border-white/15'
                "
              >
                <Check v-if="v.selected" class="size-3" stroke-width="3" />
              </span>
              <span class="flex-1 truncate">{{ v.value }}</span>
              <span class="text-xs tabular-nums opacity-60">{{ v.count }}</span>
            </button>
          </li>
        </ul>
        <button
          v-if="facet.values.length > visibleValues"
          class="mt-1 px-2 text-xs text-muted-foreground transition-colors hover:text-foreground"
          @click="toggleExpanded(facet.key)"
        >
          {{
            expandedFacets.has(facet.key)
              ? t('filter.showLess')
              : t('filter.showAll', { n: facet.values.length })
          }}
        </button>
      </template>
    </section>

    <i18n-t
      v-if="facets.length === 0"
      keypath="filter.noTags"
      tag="p"
      scope="global"
      class="px-2 text-xs leading-relaxed text-muted-foreground/70"
    >
      <template #example
        ><span class="text-foreground/70">{{ t('filter.exampleTag') }}</span></template
      >
    </i18n-t>
  </nav>
</template>
