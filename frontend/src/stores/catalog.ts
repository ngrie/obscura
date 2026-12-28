import { defineStore } from 'pinia'
import { computed, ref, shallowRef } from 'vue'
import { api, thumbUrl, type Item, type ItemPatch, type Kind, type Tags } from '@/api'

export type KindFilter = Kind | 'all'
export type SortKey = 'date' | 'title' | 'duration'
export type SortDir = 'asc' | 'desc'

export interface FacetValue {
  value: string
  count: number
  selected: boolean
}

export interface Facet {
  key: string
  values: FacetValue[]
}

const collator = new Intl.Collator('de', { sensitivity: 'base', numeric: true })

export const defaultSortDir: Record<SortKey, SortDir> = {
  date: 'desc',
  title: 'asc',
  duration: 'desc',
}

export function searchTerms(query: string): string[] {
  return query.toLocaleLowerCase('de').split(/\s+/).filter(Boolean)
}

export function matchesSearch(item: Item, terms: string[]): boolean {
  if (terms.length === 0) return true
  const title = item.title.toLocaleLowerCase('de')
  return terms.every((t) => title.includes(t))
}

/**
 * Values within one tag key are alternatives (OR), different keys must all
 * match (AND). `skipKey` ignores one key, which yields the counts for that
 * key's own facet.
 */
export function matchesTags(item: Item, filters: Tags, skipKey?: string): boolean {
  for (const [key, wanted] of Object.entries(filters)) {
    if (key === skipKey || wanted.length === 0) continue
    const have = item.tags?.[key]
    if (!have || !wanted.some((w) => have.includes(w))) return false
  }
  return true
}

export function compareItems(a: Item, b: Item, key: SortKey, dir: SortDir): number {
  let c = 0
  if (key === 'title') c = collator.compare(a.title, b.title)
  else if (key === 'duration') c = a.duration_sec - b.duration_sec
  if (c === 0) c = a.created_at < b.created_at ? -1 : a.created_at > b.created_at ? 1 : 0
  if (c === 0) c = a.id < b.id ? -1 : a.id > b.id ? 1 : 0
  return dir === 'asc' ? c : -c
}

export const useCatalogStore = defineStore('catalog', () => {
  const items = shallowRef<Item[]>([])
  const loaded = ref(false)
  const loading = ref(false)
  const loadError = ref<unknown>(null)

  const query = ref('')
  const kind = ref<KindFilter>('all')
  const tagFilters = ref<Tags>({})
  const sortKey = ref<SortKey>('date')
  const sortDir = ref<SortDir>('desc')

  const terms = computed(() => searchTerms(query.value))
  const activeTagFilters = computed(() =>
    Object.entries(tagFilters.value).flatMap(([key, values]) =>
      values.map((value) => ({ key, value })),
    ),
  )
  const isFiltering = computed(
    () => terms.value.length > 0 || kind.value !== 'all' || activeTagFilters.value.length > 0,
  )

  const filtered = computed(() =>
    items.value.filter(
      (i) =>
        (kind.value === 'all' || i.kind === kind.value) &&
        matchesSearch(i, terms.value) &&
        matchesTags(i, tagFilters.value),
    ),
  )

  const results = computed(() =>
    [...filtered.value].sort((a, b) => compareItems(a, b, sortKey.value, sortDir.value)),
  )

  const recent = computed(() =>
    [...items.value].sort((a, b) => compareItems(a, b, 'date', 'desc')).slice(0, 12),
  )

  /** Counts per kind under the search and tag filters, ignoring the kind filter. */
  const kindCounts = computed(() => {
    const counts: Record<KindFilter, number> = { all: 0, video: 0, image: 0, gif: 0, text: 0 }
    for (const i of items.value) {
      if (!matchesSearch(i, terms.value) || !matchesTags(i, tagFilters.value)) continue
      counts.all++
      counts[i.kind]++
    }
    return counts
  })

  const knownTags = computed(() => {
    const map = new Map<string, Set<string>>()
    for (const i of items.value) {
      for (const [key, values] of Object.entries(i.tags ?? {})) {
        let set = map.get(key)
        if (!set) map.set(key, (set = new Set()))
        for (const v of values) set.add(v)
      }
    }
    const out: Record<string, string[]> = {}
    for (const key of [...map.keys()].sort(collator.compare)) {
      out[key] = [...(map.get(key) ?? [])].sort(collator.compare)
    }
    return out
  })

  /** A key's counts ignore its own selection, so alternatives stay visible. */
  const facets = computed<Facet[]>(() => {
    const base = items.value.filter(
      (i) => (kind.value === 'all' || i.kind === kind.value) && matchesSearch(i, terms.value),
    )
    return Object.keys(knownTags.value)
      .map((key) => {
        const counts = new Map<string, number>()
        for (const i of base) {
          if (!matchesTags(i, tagFilters.value, key)) continue
          for (const v of new Set(i.tags?.[key] ?? [])) counts.set(v, (counts.get(v) ?? 0) + 1)
        }
        const selected = tagFilters.value[key] ?? []
        for (const v of selected) if (!counts.has(v)) counts.set(v, 0)
        const values = [...counts.entries()]
          .map(([value, count]) => ({ value, count, selected: selected.includes(value) }))
          .sort((a, b) => b.count - a.count || collator.compare(a.value, b.value))
        return { key, values }
      })
      .filter((f) => f.values.length > 0)
  })

  function byId(id: string): Item | undefined {
    return items.value.find((i) => i.id === id)
  }

  async function load() {
    loading.value = true
    loadError.value = null
    try {
      items.value = await api.listMedia()
      loaded.value = true
    } catch (err) {
      loadError.value = err
    } finally {
      loading.value = false
    }
  }

  async function update(id: string, patch: ItemPatch) {
    const updated = await api.updateMedia(id, patch)
    items.value = items.value.map((i) => (i.id === id ? updated : i))
    return updated
  }

  // Survives reset(): the browser may still hold images loaded under old URLs.
  const thumbVersions = ref<Record<string, number>>({})

  function thumbSrc(id: string): string {
    return thumbUrl(id, thumbVersions.value[id])
  }

  async function setThumb(id: string, positionSec: number) {
    await api.setThumb(id, positionSec)
    thumbVersions.value[id] = (thumbVersions.value[id] ?? 0) + 1
  }

  async function remove(id: string) {
    await api.deleteMedia(id)
    items.value = items.value.filter((i) => i.id !== id)
  }

  function setSort(key: SortKey, dir?: SortDir) {
    sortDir.value = dir ?? (key === sortKey.value ? sortDir.value : defaultSortDir[key])
    sortKey.value = key
  }

  function isTagActive(key: string, value: string) {
    return tagFilters.value[key]?.includes(value) ?? false
  }

  function setTag(key: string, value: string, active: boolean) {
    const current = tagFilters.value[key] ?? []
    const next = active
      ? current.includes(value)
        ? current
        : [...current, value]
      : current.filter((v) => v !== value)
    const copy = { ...tagFilters.value }
    if (next.length > 0) copy[key] = next
    else delete copy[key]
    tagFilters.value = copy
  }

  function toggleTag(key: string, value: string) {
    setTag(key, value, !isTagActive(key, value))
  }

  function focusTag(key: string, value: string) {
    query.value = ''
    kind.value = 'all'
    tagFilters.value = { [key]: [value] }
  }

  function clearFilters() {
    query.value = ''
    kind.value = 'all'
    tagFilters.value = {}
  }

  function reset() {
    items.value = []
    loaded.value = false
    loadError.value = null
    clearFilters()
  }

  return {
    items,
    loaded,
    loading,
    loadError,
    query,
    kind,
    tagFilters,
    sortKey,
    sortDir,
    isFiltering,
    activeTagFilters,
    filtered,
    results,
    recent,
    kindCounts,
    knownTags,
    facets,
    byId,
    load,
    update,
    thumbSrc,
    setThumb,
    remove,
    setSort,
    isTagActive,
    setTag,
    toggleTag,
    focusTag,
    clearFilters,
    reset,
  }
})
