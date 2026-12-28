import { mount } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { defineComponent, h, nextTick, ref } from 'vue'
import { useIncrementalList } from './useIncrementalList'

let observers: { callback: IntersectionObserverCallback; targets: Set<Element> }[] = []

class FakeIntersectionObserver {
  private entry: (typeof observers)[number]
  constructor(callback: IntersectionObserverCallback) {
    this.entry = { callback, targets: new Set() }
    observers.push(this.entry)
  }
  observe(el: Element) {
    this.entry.targets.add(el)
  }
  unobserve(el: Element) {
    this.entry.targets.delete(el)
  }
  disconnect() {
    this.entry.targets.clear()
  }
}

async function reachEnd() {
  for (const { callback, targets } of [...observers]) {
    const entries = [...targets].map((target) => ({ target, isIntersecting: true }))
    if (entries.length)
      callback(entries as unknown as IntersectionObserverEntry[], {} as IntersectionObserver)
  }
  await nextTick()
  await nextTick()
}

function setup(count: number) {
  const items = ref(Array.from({ length: count }, (_, i) => i))
  const filter = ref('')
  const wrapper = mount(
    defineComponent({
      setup() {
        const sentinel = ref<HTMLElement | null>(null)
        const { visible, hasMore, limit } = useIncrementalList(items, sentinel, [filter], {
          pageSize: 10,
        })
        return () => [
          visible.value.map((i) => h('li', { key: i })),
          hasMore.value ? h('div', { key: `end-${limit.value}`, ref: sentinel }) : null,
        ]
      },
    }),
  )
  return { items, filter, rendered: () => wrapper.findAll('li').length }
}

describe('useIncrementalList', () => {
  beforeEach(() => {
    observers = []
    vi.stubGlobal('IntersectionObserver', FakeIntersectionObserver)
  })
  afterEach(() => vi.unstubAllGlobals())

  it('grows page by page until everything is rendered', async () => {
    const { rendered } = setup(25)
    await nextTick()
    expect(rendered()).toBe(10)
    await reachEnd()
    expect(rendered()).toBe(20)
    await reachEnd()
    expect(rendered()).toBe(25)
  })

  it('starts over when a reset source changes, but not when items change', async () => {
    const { items, filter, rendered } = setup(40)
    await nextTick()
    await reachEnd()
    items.value = [...items.value, 40]
    await nextTick()
    expect(rendered()).toBe(20)
    filter.value = 'x'
    await nextTick()
    expect(rendered()).toBe(10)
  })
})
