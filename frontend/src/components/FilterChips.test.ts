import { mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { beforeEach, describe, expect, it } from 'vitest'
import { useCatalogStore } from '@/stores/catalog'
import FilterChips from './FilterChips.vue'

describe('FilterChips', () => {
  beforeEach(() => setActivePinia(createPinia()))

  it('renders nothing without active filters', () => {
    const wrapper = mount(FilterChips)
    expect(wrapper.find('[data-testid="chip-clear"]').exists()).toBe(false)
  })

  it('shows one removable chip per active filter', async () => {
    const store = useCatalogStore()
    store.query = 'strand'
    store.kind = 'gif'
    store.setTag('genre', 'Natur', true)
    store.setTag('genre', 'Doku', true)
    const wrapper = mount(FilterChips)
    expect(wrapper.get('[data-testid="chip-query"]').text()).toContain('strand')
    expect(wrapper.get('[data-testid="chip-kind"]').text()).toContain('GIFs')
    const tags = wrapper.findAll('[data-testid="chip-tag"]')
    expect(tags.map((t) => t.text())).toEqual(['genre: Natur', 'genre: Doku'])

    await tags[0]?.trigger('click')
    expect(store.tagFilters).toEqual({ genre: ['Doku'] })
    await wrapper.get('[data-testid="chip-kind"]').trigger('click')
    expect(store.kind).toBe('all')
    await wrapper.get('[data-testid="chip-query"]').trigger('click')
    expect(store.query).toBe('')
  })

  it('clears all filters at once', async () => {
    const store = useCatalogStore()
    store.query = 'x'
    store.setTag('jahr', '2024', true)
    const wrapper = mount(FilterChips)
    await wrapper.get('[data-testid="chip-clear"]').trigger('click')
    expect(store.isFiltering).toBe(false)
  })
})
