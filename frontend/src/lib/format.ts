import type { Item } from '@/api'
import { locale, t } from '@/i18n'

export function formatDuration(seconds: number): string {
  const total = Math.max(0, Math.round(seconds))
  const h = Math.floor(total / 3600)
  const m = Math.floor((total % 3600) / 60)
  const s = total % 60
  const ss = String(s).padStart(2, '0')
  return h > 0 ? `${h}:${String(m).padStart(2, '0')}:${ss}` : `${m}:${ss}`
}

const byteUnits = ['B', 'KiB', 'MiB', 'GiB', 'TiB']

export function formatBytes(bytes: number): string {
  let value = bytes
  let unit = 0
  while (value >= 1024 && unit < byteUnits.length - 1) {
    value /= 1024
    unit++
  }
  const digits = unit === 0 || value >= 100 ? 0 : 1
  return `${value.toLocaleString(locale.value, { maximumFractionDigits: digits })} ${byteUnits[unit]}`
}

export const formatDateTime = (iso: string) =>
  new Date(iso).toLocaleString(locale.value, { dateStyle: 'long', timeStyle: 'short' })

export function formatResolution(item: Pick<Item, 'width' | 'height'>): string {
  return item.width > 0 && item.height > 0 ? `${item.width} × ${item.height}` : ''
}

/** Short corner label: duration for moving media, otherwise resolution. */
export function cornerLabel(item: Item): string {
  if (item.duration_sec > 0 && (item.kind === 'video' || item.animated)) {
    return formatDuration(item.duration_sec)
  }
  return formatResolution(item)
}

export const displayTitle = (item: Pick<Item, 'title'>) => item.title.trim() || t('common.untitled')
