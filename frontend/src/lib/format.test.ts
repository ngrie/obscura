import { describe, expect, it } from 'vitest'
import { setLocale } from '@/i18n'
import { displayTitle, formatBytes, formatDateTime } from './format'

describe('localized formatting', () => {
  it('follows the current language', () => {
    const noon = '2026-03-05T12:00:00'
    expect(formatBytes(1536)).toBe('1,5 KiB')
    expect(formatDateTime(noon)).toContain('5. März 2026')
    expect(displayTitle({ title: ' ' })).toBe('Ohne Titel')
    setLocale('en')
    expect(formatBytes(1536)).toBe('1.5 KiB')
    expect(formatDateTime(noon)).toContain('March 5, 2026')
    expect(displayTitle({ title: ' ' })).toBe('Untitled')
  })
})
