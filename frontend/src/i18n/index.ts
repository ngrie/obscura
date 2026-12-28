import { computed, watch } from 'vue'
import { createI18n } from 'vue-i18n'
import { readTextPref, writeTextPref } from '@/lib/uiPrefs'
import { de, type Messages } from './de'
import { en } from './en'

export const localeNames = { de: 'Deutsch', en: 'English' } as const
export type Locale = keyof typeof localeNames

type KeyOf<T> = {
  [K in keyof T & string]: T[K] extends string ? K : `${K}.${KeyOf<T[K]>}`
}[keyof T & string]
export type MessageKey = KeyOf<Messages>

const isLocale = (v: string | null | undefined): v is Locale => v === 'de' || v === 'en'

/** The user's earlier choice, else the first supported browser language, else English. */
export function detectLocale(): Locale {
  const saved = readTextPref('locale')
  if (isLocale(saved)) return saved
  for (const tag of navigator.languages) {
    const language = tag.toLowerCase().split('-')[0]
    if (isLocale(language)) return language
  }
  return 'en'
}

export const i18n = createI18n({
  legacy: false,
  locale: detectLocale(),
  fallbackLocale: 'en',
  messages: { de, en },
})

export const locale = computed<Locale>(() => i18n.global.locale.value)

watch(locale, (l) => (document.documentElement.lang = l), { immediate: true, flush: 'sync' })

export function setLocale(next: Locale) {
  i18n.global.locale.value = next
  writeTextPref('locale', next)
}

/** Translates a known key. A number as second argument selects the plural form. */
export function t(key: MessageKey, params: Record<string, unknown> | number = {}): string {
  return typeof params === 'number' ? i18n.global.t(key, params) : i18n.global.t(key, params)
}
