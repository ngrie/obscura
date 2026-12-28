/*
 * The only place that may touch browser storage. It holds non-sensitive UI
 * preferences (booleans and the language under fixed keys) and never catalog
 * data, titles, tags or media.
 */
type BooleanPref = 'sidebarCollapsed'
type TextPref = 'locale'

const prefix = 'obscura.ui.'

export function readTextPref(name: TextPref | BooleanPref): string | null {
  try {
    // eslint-disable-next-line no-restricted-globals -- non-sensitive UI preference
    return localStorage.getItem(prefix + name)
  } catch {
    return null
  }
}

export function writeTextPref(name: TextPref | BooleanPref, value: string) {
  try {
    // eslint-disable-next-line no-restricted-globals -- non-sensitive UI preference
    localStorage.setItem(prefix + name, value)
  } catch {
    // storage may be unavailable (private mode); the preference is optional
  }
}

export function readPref(name: BooleanPref, fallback: boolean): boolean {
  const v = readTextPref(name)
  return v === null ? fallback : v === '1'
}

export function writePref(name: BooleanPref, value: boolean) {
  writeTextPref(name, value ? '1' : '0')
}
