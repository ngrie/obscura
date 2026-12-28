import { defineStore } from 'pinia'
import { computed, ref } from 'vue'
import {
  subscribeJobs,
  uploadFile,
  type Job,
  type JobState,
  type Kind,
  type SessionEndReason,
  type UploadParams,
} from '@/api'
import { errorText, jobErrorText } from '@/api/errors'
import { t } from '@/i18n'
import { randomId } from '@/lib/randomId'

export type UploadPhase = 'pending' | 'uploading' | 'submitted' | 'failed' | 'canceled'

export interface LocalUpload {
  id: string
  label: string
  kind: Kind | null
  size: number
  loaded: number
  phase: UploadPhase
  params: UploadParams
  /** Identifies the job while the upload is running; new for every attempt. */
  uploadId?: string
  jobId?: string
  /** Kept untranslated so the text follows a language switch. */
  error?: unknown
  abort?: () => void
}

export type EntryState = 'pending' | JobState

export interface QueueEntry {
  key: string
  label: string
  kind: Kind | null
  state: EntryState
  /** 0..1 while uploading. */
  progress: number
  error?: string
  itemId?: string
  localId?: string
}

export interface JobsHooks {
  /** A job finished with an item that is not in the catalog yet. */
  onItemsAdded: () => void
  onSessionEnd: (reason: SessionEndReason) => void
  /** The event stream failed for good; returns whether to reconnect. */
  onStreamClosed: () => Promise<boolean>
}

const active: JobState[] = ['uploading', 'queued', 'processing']
let nextId = 1

export const useJobsStore = defineStore('jobs', () => {
  const uploads = ref<LocalUpload[]>([])
  const jobs = ref<Job[]>([])
  const dismissed = ref(new Set<string>())
  const handledItems = new Set<string>()
  let unsubscribe: (() => void) | null = null
  let reconnectTimer: ReturnType<typeof setTimeout> | undefined
  let hooks: JobsHooks | null = null
  let knownItem: (id: string) => boolean = () => false

  const jobById = computed(() => new Map(jobs.value.map((j) => [j.id, j])))

  const entries = computed<QueueEntry[]>(() => {
    const out: QueueEntry[] = []
    const own = new Set<string>()
    const ownUploads = new Set<string>()
    for (const u of uploads.value) {
      if (u.jobId) own.add(u.jobId)
      if (u.uploadId) ownUploads.add(u.uploadId)
      const key = `local:${u.id}`
      if (dismissed.value.has(key)) continue
      const entry: QueueEntry = {
        key,
        label: u.label,
        kind: u.kind,
        state: 'pending',
        progress: u.size > 0 ? Math.min(1, u.loaded / u.size) : 0,
        localId: u.id,
      }
      if (u.phase === 'uploading') entry.state = 'uploading'
      else if (u.phase === 'failed')
        Object.assign(entry, { state: 'failed', error: errorText(u.error) })
      else if (u.phase === 'canceled')
        Object.assign(entry, { state: 'canceled', error: t('jobErrors.canceled') })
      else if (u.phase === 'submitted') {
        const job = u.jobId ? jobById.value.get(u.jobId) : undefined
        entry.progress = 1
        entry.state = job?.state ?? 'queued'
        if (job?.kind) entry.kind = job.kind
        if (job?.item_id) entry.itemId = job.item_id
        if (job?.state === 'failed' || job?.state === 'canceled')
          entry.error = jobErrorText(job.error)
      }
      out.push(entry)
    }
    // Jobs started from another browser or tab, while they are running.
    for (const j of jobs.value) {
      if (own.has(j.id) || (j.upload_id && ownUploads.has(j.upload_id))) continue
      if (!active.includes(j.state) || dismissed.value.has(`job:${j.id}`)) continue
      out.push({
        key: `job:${j.id}`,
        label: t('queue.otherSession'),
        kind: j.kind ?? null,
        state: j.state,
        progress: 0,
      })
    }
    return out
  })

  const busyCount = computed(
    () => entries.value.filter((e) => e.state === 'pending' || active.includes(e.state)).length,
  )
  const uploadingCount = computed(
    () => uploads.value.filter((u) => u.phase === 'pending' || u.phase === 'uploading').length,
  )
  const failedCount = computed(() => entries.value.filter((e) => e.state === 'failed').length)

  function configure(h: JobsHooks, isKnownItem: (id: string) => boolean) {
    hooks = h
    knownItem = isKnownItem
  }

  function applyJobs(next: Job[]) {
    jobs.value = next
    let added = false
    for (const j of next) {
      if (j.state !== 'done' || !j.item_id || handledItems.has(j.item_id)) continue
      handledItems.add(j.item_id)
      if (!knownItem(j.item_id)) added = true
    }
    if (added) hooks?.onItemsAdded()
  }

  function connect() {
    if (unsubscribe) return
    clearTimeout(reconnectTimer)
    unsubscribe = subscribeJobs({
      onJobs: applyJobs,
      onEnd: (reason) => {
        unsubscribe = null
        hooks?.onSessionEnd(reason)
      },
      onError: (closed) => {
        if (!closed) return
        unsubscribe?.()
        unsubscribe = null
        void hooks?.onStreamClosed().then((retry) => {
          if (retry) reconnectTimer = setTimeout(connect, 3000)
        })
      },
    })
  }

  function disconnect() {
    clearTimeout(reconnectTimer)
    unsubscribe?.()
    unsubscribe = null
  }

  function enqueue(params: UploadParams, kind: Kind | null) {
    uploads.value.push({
      id: String(nextId++),
      label: params.title.trim() || params.file.name,
      kind,
      size: params.file.size,
      loaded: 0,
      phase: 'pending',
      params,
    })
    pump()
  }

  function find(id: string) {
    return uploads.value.find((u) => u.id === id)
  }

  /** Uploads one file at a time so each gets the full bandwidth. */
  function pump() {
    if (uploads.value.some((u) => u.phase === 'uploading')) return
    const next = uploads.value.find((u) => u.phase === 'pending')
    if (!next) return
    const id = next.id
    next.phase = 'uploading'
    const uploadId = randomId()
    next.uploadId = uploadId
    const handle = uploadFile(next.params, uploadId, (loaded) => {
      const u = find(id)
      if (u) u.loaded = loaded
    })
    next.abort = handle.abort
    handle.promise
      .then((res) => {
        const u = find(id)
        if (!u) return
        u.phase = 'submitted'
        u.jobId = res.job_id
        u.loaded = u.size
        if (!jobById.value.has(res.job_id)) jobs.value = [...jobs.value, res.job]
      })
      .catch((err: unknown) => {
        const u = find(id)
        if (!u || u.phase === 'canceled') return
        u.phase = 'failed'
        u.error = err
      })
      .finally(() => {
        const u = find(id)
        if (u) {
          delete u.abort
          // Keep the file only while a retry is possible.
          if (u.phase !== 'failed') u.params = { ...u.params, file: new File([], '') }
        }
        pump()
      })
  }

  function cancel(id: string) {
    const u = find(id)
    if (!u) return
    if (u.phase === 'pending') {
      u.phase = 'canceled'
      pump()
    } else if (u.phase === 'uploading') {
      u.phase = 'canceled'
      u.abort?.()
    }
  }

  function retry(id: string) {
    const u = find(id)
    if (!u || u.phase !== 'failed' || u.params.file.size === 0) return
    u.phase = 'pending'
    u.loaded = 0
    delete u.error
    pump()
  }

  function dismiss(key: string) {
    dismissed.value = new Set(dismissed.value).add(key)
  }

  function clearFinished() {
    const next = new Set(dismissed.value)
    for (const e of entries.value) {
      if (e.state === 'done' || e.state === 'failed' || e.state === 'canceled') next.add(e.key)
    }
    dismissed.value = next
  }

  function reset() {
    disconnect()
    for (const u of uploads.value) {
      if (u.phase === 'uploading' || u.phase === 'pending') u.phase = 'canceled'
      u.abort?.()
    }
    uploads.value = []
    jobs.value = []
    dismissed.value = new Set()
    handledItems.clear()
  }

  return {
    uploads,
    jobs,
    entries,
    busyCount,
    uploadingCount,
    failedCount,
    configure,
    applyJobs,
    connect,
    disconnect,
    enqueue,
    cancel,
    retry,
    dismiss,
    clearFinished,
    reset,
  }
})
