export type Kind = 'video' | 'image' | 'gif' | 'text'

export type Tags = Record<string, string[]>

export interface Item {
  id: string
  kind: Kind
  mime_type: string
  title: string
  /** May be null for items without tags. */
  tags: Tags | null
  duration_sec: number
  animated: boolean
  width: number
  height: number
  size_bytes: number
  created_at: string
}

export interface ItemPatch {
  title?: string
  tags?: Tags
}

export type JobState = 'uploading' | 'queued' | 'processing' | 'done' | 'failed' | 'canceled'

export type JobError = 'canceled' | 'unsupported format' | 'invalid input' | 'processing failed'

export interface Job {
  id: string
  upload_id?: string
  state: JobState
  bytes_received: number
  kind?: Kind
  item_id?: string
  error?: JobError
  created_at: string
  updated_at: string
}

export interface Status {
  initialized: boolean
  authenticated: boolean
  recovered: boolean
  max_upload_bytes: number
  max_text_bytes: number
  min_password_length: number
}

export interface UploadAccepted {
  job_id: string
  job: Job
}

export type SessionEndReason = 'locked' | 'session_ended'
