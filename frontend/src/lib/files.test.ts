import { describe, expect, it } from 'vitest'
import {
  exceededUploadLimit,
  fitsUploadLimit,
  guessKind,
  titleFromFileName,
  titleFromText,
} from './files'

describe('guessKind', () => {
  it.each([
    [{ name: 'a.mp4', type: 'video/mp4' }, 'video'],
    [{ name: 'clip.MKV', type: '' }, 'video'],
    [{ name: 'a.gif', type: 'image/gif' }, 'gif'],
    [{ name: 'photo.jpeg', type: 'image/jpeg' }, 'image'],
    [{ name: 'x.avif', type: '' }, 'image'],
    [{ name: 'notes.txt', type: 'text/plain' }, 'text'],
    [{ name: 'page.html', type: 'text/html' }, 'text'],
    [{ name: 'README.md', type: '' }, 'text'],
    [{ name: 'clip.ts', type: '' }, 'video'],
    [{ name: 'x.heic', type: 'image/heic' }, null],
    [{ name: 'x.svg', type: 'image/svg+xml' }, null],
  ] as const)('%j → %s', (file, kind) => {
    expect(guessKind(file)).toBe(kind)
  })
})

describe('titleFromFileName', () => {
  it('drops the extension and underscores', () => {
    expect(titleFromFileName('Urlaub_2024_Strand.mp4')).toBe('Urlaub 2024 Strand')
    expect(titleFromFileName('no-extension')).toBe('no-extension')
    expect(titleFromFileName('v1.2 final.mov')).toBe('v1.2 final')
  })
})

describe('titleFromText', () => {
  it('uses the first line that is not blank', () => {
    expect(titleFromText('\n  \n  Einkauf \t heute \nMilch')).toBe('Einkauf heute')
    expect(titleFromText(' \n ')).toBe('')
  })

  it('shortens long lines without splitting characters', () => {
    expect(titleFromText('😀'.repeat(80))).toBe('😀'.repeat(80))
    expect(titleFromText('😀'.repeat(81))).toBe(`${'😀'.repeat(79)}…`)
  })
})

describe('exceededUploadLimit', () => {
  it('applies the text limit to texts only', () => {
    const limits = { maxTextBytes: 10, maxUploadBytes: 1024 * 1024 }
    expect(exceededUploadLimit('text', 10, limits)).toBe(0)
    expect(exceededUploadLimit('text', 11, limits)).toBe(10)
    expect(exceededUploadLimit('image', 11, limits)).toBe(0)
    expect(exceededUploadLimit('image', 1024 * 1024, limits)).toBe(1024 * 1024)
  })
})

describe('fitsUploadLimit', () => {
  it('leaves room for the multipart overhead', () => {
    expect(fitsUploadLimit(1024, 1024 * 1024)).toBe(true)
    expect(fitsUploadLimit(1024 * 1024, 1024 * 1024)).toBe(false)
    expect(fitsUploadLimit(10, 0)).toBe(true)
  })
})
