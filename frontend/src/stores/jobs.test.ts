import { createPinia, setActivePinia } from 'pinia'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { ApiError, type Job } from '@/api'
import { setLocale } from '@/i18n'
import { useJobsStore } from './jobs'

const upload = vi.hoisted(() => ({
  resolve: null as ((v: unknown) => void) | null,
  reject: null as ((e: unknown) => void) | null,
  progress: null as ((loaded: number, total: number) => void) | null,
  calls: 0,
  ids: [] as string[],
}))

vi.mock('@/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api')>()
  return {
    ...actual,
    uploadFile: (
      _params: unknown,
      uploadId: string,
      onProgress: (l: number, t: number) => void,
    ) => {
      upload.calls++
      upload.ids.push(uploadId)
      upload.progress = onProgress
      return {
        promise: new Promise((resolve, reject) => {
          upload.resolve = resolve
          upload.reject = reject
        }),
        abort: vi.fn(),
      }
    },
    subscribeJobs: () => () => {},
  }
})

function job(overrides: Partial<Job>): Job {
  return {
    id: 'j1',
    state: 'queued',
    bytes_received: 0,
    created_at: '2026-01-01T00:00:00Z',
    updated_at: '2026-01-01T00:00:00Z',
    ...overrides,
  }
}

function params(name = 'clip.mp4', size = 100) {
  return {
    file: new File([new Uint8Array(size)], name),
    title: 'Clip',
    tags: {},
    downscale720p: false,
  }
}

const flush = () => new Promise((r) => setTimeout(r, 0))

describe('jobs store', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    upload.calls = 0
    upload.ids = []
  })

  it('tracks upload progress and then the server job', async () => {
    const store = useJobsStore()
    store.enqueue(params(), 'video')
    expect(store.entries[0]).toMatchObject({ state: 'uploading', label: 'Clip', progress: 0 })
    upload.progress?.(50, 100)
    expect(store.entries[0]?.progress).toBe(0.5)

    upload.resolve?.({ job_id: 'j1', job: job({ state: 'queued' }) })
    await flush()
    expect(store.entries[0]).toMatchObject({ state: 'queued', progress: 1 })

    store.applyJobs([job({ state: 'processing' })])
    expect(store.entries[0]?.state).toBe('processing')
    store.applyJobs([job({ state: 'failed', error: 'unsupported format' })])
    expect(store.entries[0]).toMatchObject({ state: 'failed', error: 'Format nicht unterstützt' })
    expect(store.failedCount).toBe(1)
  })

  it('uploads one file at a time', async () => {
    const store = useJobsStore()
    store.enqueue(params('a.mp4'), 'video')
    store.enqueue(params('b.mp4'), 'video')
    expect(upload.calls).toBe(1)
    expect(store.entries.map((e) => e.state)).toEqual(['uploading', 'pending'])
    upload.resolve?.({ job_id: 'j1', job: job({}) })
    await flush()
    expect(upload.calls).toBe(2)
  })

  it('reports finished items that are not in the catalog exactly once', () => {
    const store = useJobsStore()
    const onItemsAdded = vi.fn()
    const known = new Set(['known'])
    store.configure({ onItemsAdded, onSessionEnd: vi.fn(), onStreamClosed: vi.fn() }, (id) =>
      known.has(id),
    )
    store.applyJobs([job({ state: 'done', item_id: 'known' })])
    expect(onItemsAdded).not.toHaveBeenCalled()
    store.applyJobs([job({ id: 'j2', state: 'done', item_id: 'new' })])
    store.applyJobs([job({ id: 'j2', state: 'done', item_id: 'new' })])
    expect(onItemsAdded).toHaveBeenCalledTimes(1)
  })

  it('shows running jobs of other sessions but not their finished ones', () => {
    const store = useJobsStore()
    store.applyJobs([job({ id: 'x', state: 'processing' }), job({ id: 'y', state: 'done' })])
    expect(store.entries.map((e) => e.key)).toEqual(['job:x'])
    expect(store.busyCount).toBe(1)
  })

  it('recognizes the job of its own upload before the upload completes', () => {
    const store = useJobsStore()
    store.enqueue(params(), 'video')
    store.applyJobs([
      job({ id: 'own', state: 'uploading', upload_id: upload.ids[0] }),
      job({ id: 'foreign', state: 'uploading', upload_id: 'foreign' }),
      job({ id: 'anonymous', state: 'uploading' }),
    ])
    expect(store.entries.map((e) => e.key)).toEqual([
      `local:${store.uploads[0]!.id}`,
      'job:foreign',
      'job:anonymous',
    ])
  })

  it('marks failed uploads and allows a retry', async () => {
    const store = useJobsStore()
    store.enqueue(params(), 'video')
    upload.reject?.(new Error('boom'))
    await flush()
    expect(store.entries[0]?.state).toBe('failed')
    const id = store.uploads[0]!.id
    store.retry(id)
    expect(store.entries[0]?.state).toBe('uploading')
    expect(upload.calls).toBe(2)
    expect(upload.ids[1]).not.toBe(upload.ids[0])
  })

  it('translates errors of failed uploads when the language changes', async () => {
    const store = useJobsStore()
    store.enqueue(params(), 'video')
    upload.reject?.(new ApiError(413, 'too_large', 'x'))
    await flush()
    expect(store.entries[0]?.error).toBe('Die Datei ist zu groß.')
    setLocale('en')
    expect(store.entries[0]?.error).toBe('The file is too large.')
  })

  it('clears finished entries and resets everything', async () => {
    const store = useJobsStore()
    store.enqueue(params(), 'video')
    upload.resolve?.({ job_id: 'j1', job: job({ state: 'done', item_id: 'i' }) })
    await flush()
    store.clearFinished()
    expect(store.entries).toEqual([])
    store.reset()
    expect(store.uploads).toEqual([])
  })
})
