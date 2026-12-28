import { createPinia, setActivePinia } from 'pinia'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { api } from '@/api'
import { makeItem } from '@/test/fixtures'
import { useCatalogStore } from './catalog'

const beach = makeItem({
  title: 'Sonnenuntergang am Strand',
  kind: 'video',
  duration_sec: 120,
  created_at: '2026-03-01T10:00:00Z',
  tags: { genre: ['Natur', 'Doku'], jahr: ['2024'] },
})
const city = makeItem({
  title: 'Stadt bei Nacht',
  kind: 'image',
  created_at: '2026-03-03T10:00:00Z',
  tags: { genre: ['Urban'], jahr: ['2024'] },
})
const loop = makeItem({
  title: 'Ärger im Loop',
  kind: 'gif',
  animated: true,
  duration_sec: 3,
  created_at: '2026-03-02T10:00:00Z',
  tags: { genre: ['Natur'] },
})
const bare = makeItem({
  title: 'ohne tags',
  kind: 'video',
  duration_sec: 600,
  created_at: '2026-02-01T10:00:00Z',
  tags: null,
})

function setup() {
  const store = useCatalogStore()
  store.items = [beach, city, loop, bare]
  store.loaded = true
  return store
}

const ids = (items: { id: string }[]) => items.map((i) => i.id)

describe('catalog store', () => {
  beforeEach(() => setActivePinia(createPinia()))

  it('sorts newest first by default', () => {
    const store = setup()
    expect(ids(store.results)).toEqual(ids([city, loop, beach, bare]))
    expect(store.isFiltering).toBe(false)
  })

  it('searches titles case-insensitively and requires every term', () => {
    const store = setup()
    store.query = 'SONNE'
    expect(ids(store.results)).toEqual([beach.id])
    store.query = 'ärger LOOP'
    expect(ids(store.results)).toEqual([loop.id])
    store.query = 'sonne nacht'
    expect(store.results).toEqual([])
    expect(store.isFiltering).toBe(true)
  })

  it('filters by kind and counts kinds independent of the kind filter', () => {
    const store = setup()
    store.kind = 'video'
    expect(ids(store.results)).toEqual(ids([beach, bare]))
    expect(store.kindCounts).toEqual({ all: 4, video: 2, image: 1, gif: 1, text: 0 })
    store.query = 'stadt'
    expect(store.kindCounts).toEqual({ all: 1, video: 0, image: 1, gif: 0, text: 0 })
  })

  it('combines values of one tag key with OR and different keys with AND', () => {
    const store = setup()
    store.toggleTag('genre', 'Natur')
    expect(ids(store.results)).toEqual(ids([loop, beach]))
    store.toggleTag('genre', 'Urban')
    expect(ids(store.results)).toEqual(ids([city, loop, beach]))
    store.toggleTag('jahr', '2024')
    expect(ids(store.results)).toEqual(ids([city, beach]))
    store.toggleTag('genre', 'Natur')
    store.toggleTag('genre', 'Urban')
    expect(store.tagFilters).toEqual({ jahr: ['2024'] })
  })

  it('computes facet counts that ignore the own key but respect the others', () => {
    const store = setup()
    store.setTag('jahr', '2024', true)
    const genre = store.facets.find((f) => f.key === 'genre')
    expect(genre?.values).toEqual([
      { value: 'Doku', count: 1, selected: false },
      { value: 'Natur', count: 1, selected: false },
      { value: 'Urban', count: 1, selected: false },
    ])
    const jahr = store.facets.find((f) => f.key === 'jahr')
    expect(jahr?.values).toEqual([{ value: '2024', count: 2, selected: true }])
  })

  it('orders facet values by count and keeps selected values without matches', () => {
    const store = setup()
    expect(store.facets.map((f) => f.key)).toEqual(['genre', 'jahr'])
    expect(store.facets[0]?.values.map((v) => [v.value, v.count])).toEqual([
      ['Natur', 2],
      ['Doku', 1],
      ['Urban', 1],
    ])
    store.query = 'stadt'
    store.setTag('genre', 'Doku', true)
    const genre = store.facets.find((f) => f.key === 'genre')
    expect(genre?.values.find((v) => v.value === 'Doku')).toEqual({
      value: 'Doku',
      count: 0,
      selected: true,
    })
  })

  it('hides facets without any value under the current filters', () => {
    const store = setup()
    store.kind = 'gif'
    expect(store.facets.map((f) => f.key)).toEqual(['genre'])
  })

  it('sorts by title, duration and date in both directions', () => {
    const store = setup()
    store.setSort('title')
    expect(store.sortDir).toBe('asc')
    expect(store.results.map((i) => i.title)).toEqual([
      'Ärger im Loop',
      'ohne tags',
      'Sonnenuntergang am Strand',
      'Stadt bei Nacht',
    ])
    store.setSort('duration')
    expect(store.sortDir).toBe('desc')
    expect(ids(store.results)).toEqual(ids([bare, beach, loop, city]))
    store.setSort('duration', 'asc')
    expect(ids(store.results)).toEqual(ids([city, loop, beach, bare]))
    store.setSort('date', 'asc')
    expect(ids(store.results)).toEqual(ids([bare, beach, loop, city]))
  })

  it('lists known tags for autocompletion', () => {
    const store = setup()
    expect(store.knownTags).toEqual({ genre: ['Doku', 'Natur', 'Urban'], jahr: ['2024'] })
  })

  it('focusTag replaces all filters with a single tag', () => {
    const store = setup()
    store.query = 'x'
    store.kind = 'image'
    store.focusTag('genre', 'Natur')
    expect(store.query).toBe('')
    expect(store.kind).toBe('all')
    expect(store.activeTagFilters).toEqual([{ key: 'genre', value: 'Natur' }])
  })

  it('updates and removes items through the API', async () => {
    const store = setup()
    const updated = { ...beach, title: 'Neu' }
    vi.spyOn(api, 'updateMedia').mockResolvedValue(updated)
    vi.spyOn(api, 'deleteMedia').mockResolvedValue(undefined)
    await store.update(beach.id, { title: 'Neu' })
    expect(store.byId(beach.id)?.title).toBe('Neu')
    await store.remove(city.id)
    expect(store.byId(city.id)).toBeUndefined()
  })

  it('reset forgets items and filters', () => {
    const store = setup()
    store.query = 'a'
    store.reset()
    expect(store.items).toEqual([])
    expect(store.loaded).toBe(false)
    expect(store.query).toBe('')
  })

  it('changes the thumbnail URL once a new thumbnail is set', async () => {
    const store = setup()
    const setThumb = vi.spyOn(api, 'setThumb').mockResolvedValue()
    const before = store.thumbSrc(beach.id)
    await store.setThumb(beach.id, 12.5)
    expect(setThumb).toHaveBeenCalledWith(beach.id, 12.5)
    const after = store.thumbSrc(beach.id)
    expect(after).not.toBe(before)
    store.reset()
    expect(store.thumbSrc(beach.id)).toBe(after)

    setThumb.mockRejectedValue(new Error('failed'))
    await expect(store.setThumb(beach.id, 1)).rejects.toThrow()
    expect(store.thumbSrc(beach.id)).toBe(after)
  })
})
