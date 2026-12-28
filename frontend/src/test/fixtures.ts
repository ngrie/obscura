import type { Item, Kind, Tags } from '@/api'

let seq = 0

export function makeItem(
  overrides: Partial<Item> & { kind?: Kind; tags?: Tags | null } = {},
): Item {
  seq++
  return {
    id: `00000000-0000-4000-8000-${String(seq).padStart(12, '0')}`,
    kind: 'video',
    mime_type: 'video/mp4',
    title: `Item ${seq}`,
    tags: {},
    duration_sec: 0,
    animated: false,
    width: 1920,
    height: 1080,
    size_bytes: 1000,
    created_at: `2026-01-${String((seq % 28) + 1).padStart(2, '0')}T10:00:00Z`,
    ...overrides,
  }
}
