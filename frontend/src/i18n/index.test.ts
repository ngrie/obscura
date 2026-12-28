import { afterEach, describe, expect, it, vi } from 'vitest'
import { readTextPref, writeTextPref } from '@/lib/uiPrefs'
import { de } from './de'
import { en } from './en'
import { detectLocale, locale, setLocale, t } from './index'

/* eslint-disable no-restricted-globals -- resets the stored preference between tests */
afterEach(() => {
  localStorage.clear()
  vi.restoreAllMocks()
})
/* eslint-enable no-restricted-globals */

const browserLanguages = (...tags: string[]) =>
  vi.spyOn(navigator, 'languages', 'get').mockReturnValue(tags)

describe('detectLocale', () => {
  it.each([
    [['de-AT', 'en'], 'de'],
    [['en-GB', 'de'], 'en'],
    [['fr', 'de'], 'de'],
    [['fr'], 'en'],
    [[], 'en'],
  ] as const)('%j → %s', (tags, expected) => {
    browserLanguages(...tags)
    expect(detectLocale()).toBe(expected)
  })

  it('prefers the saved choice but ignores unknown values', () => {
    browserLanguages('de')
    writeTextPref('locale', 'en')
    expect(detectLocale()).toBe('en')
    writeTextPref('locale', 'xx')
    expect(detectLocale()).toBe('de')
  })
})

describe('setLocale', () => {
  it('translates, updates the document and remembers the choice', () => {
    setLocale('en')
    expect(locale.value).toBe('en')
    expect(t('topBar.lock')).toBe('Lock')
    expect(document.documentElement.lang).toBe('en')
    expect(readTextPref('locale')).toBe('en')
  })
})

describe('messages', () => {
  const flatten = (node: object, path = ''): [string, string][] =>
    Object.entries(node).flatMap(([key, value]: [string, unknown]) =>
      typeof value === 'string'
        ? [[path + key, value] as [string, string]]
        : flatten(value as object, `${path}${key}.`),
    )
  const placeholders = (s: string) => [...new Set(s.match(/\{\w+\}/g))].sort()
  const english = new Map(flatten(en))

  it.each(flatten(de))('%s has the same placeholders and plural forms', (key, text) => {
    const other = english.get(key) ?? ''
    expect(placeholders(other)).toEqual(placeholders(text))
    expect(other.split('|')).toHaveLength(text.split('|').length)
  })

  it('selects plural forms', () => {
    expect([0, 1, 3].map((n) => t('upload.submit', n))).toEqual([
      'Hochladen',
      '1 Datei hochladen',
      '3 Dateien hochladen',
    ])
  })
})
