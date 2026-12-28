import type { Kind } from '@/api'

const videoExtensions = new Set([
  'mp4',
  'm4v',
  'mov',
  'mkv',
  'webm',
  'avi',
  'wmv',
  'flv',
  'mpg',
  'mpeg',
  'ts',
  'm2ts',
  'mts',
  '3gp',
  'ogv',
])
const imageExtensions = new Set(['jpg', 'jpeg', 'png', 'webp', 'avif'])
/** Needed besides text/*, because browsers do not know the type of all of these. */
export const textExtensions = [
  'txt',
  'md',
  'markdown',
  'log',
  'csv',
  'tsv',
  'json',
  'xml',
  'yaml',
  'yml',
  'toml',
  'ini',
  'conf',
  'srt',
  'vtt',
]

/** Best guess of the media kind; the server makes the final decision. */
export function guessKind(file: Pick<File, 'name' | 'type'>): Kind | null {
  const type = file.type.toLowerCase()
  const ext = file.name.toLowerCase().split('.').pop() ?? ''
  if (type === 'image/gif' || ext === 'gif') return 'gif'
  if (type.startsWith('video/') || videoExtensions.has(ext)) return 'video'
  if (/^image\/(jpeg|png|webp|avif)$/.test(type) || imageExtensions.has(ext)) return 'image'
  if (type.startsWith('text/') || textExtensions.includes(ext)) return 'text'
  return null
}

/** Title suggestion from a file name; the name itself never leaves the browser. */
export function titleFromFileName(name: string): string {
  const base = name.replace(/\.[^./\\]{1,8}$/, '')
  return base.replace(/[_]+/g, ' ').replace(/\s+/g, ' ').trim()
}

/** Room for the multipart framing and form fields around the file. */
export const uploadOverheadBytes = 64 * 1024

export function fitsUploadLimit(size: number, maxUploadBytes: number): boolean {
  return maxUploadBytes <= 0 || size + uploadOverheadBytes <= maxUploadBytes
}
