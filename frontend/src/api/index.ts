import { request, requestText } from './client'
import type { Item, ItemPatch, Job, Status } from './types'

export * from './types'
export { ApiError, onUnauthorized } from './client'
export { uploadFile, type Downscale, type UploadParams, type UploadHandle } from './upload'
export { subscribeJobs, type JobEventHandlers } from './events'

export const api = {
  status: () => request<Status>('GET', '/api/status'),
  setup: (password: string) => request<Status>('POST', '/api/setup', { password }),
  login: (password: string) => request<Status>('POST', '/api/login', { password }),
  logout: () => request<void>('POST', '/api/logout'),
  lock: () => request<void>('POST', '/api/lock'),
  changePassword: (currentPassword: string, newPassword: string) =>
    request<void>('POST', '/api/password', {
      current_password: currentPassword,
      new_password: newPassword,
    }),
  listMedia: () => request<{ items: Item[] }>('GET', '/api/media').then((r) => r.items),
  textContent: (id: string) => requestText(contentUrl(id)),
  updateMedia: (id: string, patch: ItemPatch) =>
    request<Item>('PATCH', `/api/media/${encodeURIComponent(id)}`, patch),
  setThumb: (id: string, positionSec: number) =>
    request<void>('PUT', `/api/media/${encodeURIComponent(id)}/thumb`, {
      position_sec: positionSec,
    }),
  deleteMedia: (id: string) => request<void>('DELETE', `/api/media/${encodeURIComponent(id)}`),
  listJobs: () => request<{ jobs: Job[] }>('GET', '/api/jobs').then((r) => r.jobs),
}

/** The server ignores `version`; a new one makes the browser fetch the image again. */
export const thumbUrl = (id: string, version = 0) =>
  `/api/media/${encodeURIComponent(id)}/thumb` + (version > 0 ? `?v=${version}` : '')
export const contentUrl = (id: string) => `/api/media/${encodeURIComponent(id)}/content`
