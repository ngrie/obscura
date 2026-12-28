import { useIntersectionObserver } from '@vueuse/core'
import { computed, ref, watch, type Ref, type WatchSource } from 'vue'

/**
 * Exposes a growing slice of `items`. Render the `sentinel` element after the
 * list while `hasMore` is true, keyed by `limit`: the observer only reports
 * changes, so a sentinel that stays in range must be replaced.
 */
export function useIncrementalList<T>(
  items: Ref<T[]>,
  sentinel: Readonly<Ref<HTMLElement | null>>,
  resetOn: WatchSource[],
  { pageSize = 60, rootMargin = '1200px 0px' } = {},
) {
  const limit = ref(pageSize)
  const visible = computed(() => items.value.slice(0, limit.value))
  const hasMore = computed(() => items.value.length > limit.value)

  watch(resetOn, () => {
    limit.value = pageSize
  })

  useIntersectionObserver(
    sentinel,
    (entries) => {
      if (hasMore.value && entries.some((e) => e.isIntersecting)) limit.value += pageSize
    },
    { rootMargin },
  )

  return { visible, hasMore, limit }
}
