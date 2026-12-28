import { ApiError, parseRetryAfter, toApiError } from './client'
import type { Tags, UploadAccepted } from './types'

/** Target length of a video's shorter edge in pixels. */
export type Downscale = 720 | 1080

export interface UploadParams {
  file: File
  title: string
  tags: Tags
  /** null keeps the original size. */
  downscale: Downscale | null
}

export interface UploadHandle {
  promise: Promise<UploadAccepted>
  abort: () => void
}

/**
 * Uploads via XMLHttpRequest because fetch() cannot report upload progress.
 * Form fields precede the file so the server sees them before the large part.
 */
export function uploadFile(
  params: UploadParams,
  uploadId: string,
  onProgress: (loaded: number, total: number) => void,
): UploadHandle {
  const xhr = new XMLHttpRequest()
  const form = new FormData()
  form.append('upload_id', uploadId)
  form.append('title', params.title)
  if (Object.keys(params.tags).length > 0) form.append('tags', JSON.stringify(params.tags))
  if (params.downscale) form.append('downscale', String(params.downscale))
  form.append('file', params.file)

  const promise = new Promise<UploadAccepted>((resolve, reject) => {
    xhr.upload.addEventListener('progress', (e) => {
      if (e.lengthComputable) onProgress(e.loaded, e.total)
    })
    xhr.addEventListener('load', () => {
      let body: unknown = null
      try {
        body = JSON.parse(xhr.responseText)
      } catch {
        // non-JSON body, handled below
      }
      if (xhr.status >= 200 && xhr.status < 300 && body) {
        resolve(body as UploadAccepted)
        return
      }
      reject(toApiError(xhr.status, body, parseRetryAfter(xhr.getResponseHeader('Retry-After'))))
    })
    xhr.addEventListener('error', () => reject(new ApiError(0, 'network', 'network error')))
    xhr.addEventListener('abort', () => reject(new ApiError(0, 'aborted', 'upload aborted')))
    xhr.open('POST', '/api/upload')
    xhr.setRequestHeader('Accept', 'application/json')
    xhr.send(form)
  })
  return { promise, abort: () => xhr.abort() }
}
