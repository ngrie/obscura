import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { nextTick } from 'vue'
import { useJobsStore } from '@/stores/jobs'
import { useVaultStore } from '@/stores/vault'
import UploadDialog from './UploadDialog.vue'

const file = (name: string, type: string, size = 10) =>
  new File([new Uint8Array(size)], name, { type })

const body = () => document.body
const all = (sel: string) => [...body().querySelectorAll<HTMLElement>(sel)]

async function setup(files: File[]) {
  const wrapper = mount(UploadDialog, {
    props: { open: true, 'onUpdate:open': (v: boolean) => void wrapper.setProps({ open: v }) },
    attachTo: document.body,
  })
  await flushPromises()
  wrapper.vm.addFiles(files)
  await nextTick()
  return wrapper
}

describe('UploadDialog', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    useVaultStore().status = {
      initialized: true,
      authenticated: true,
      recovered: false,
      max_upload_bytes: 1024 * 1024,
      max_text_bytes: 2048,
      min_password_length: 8,
    }
  })
  afterEach(() => {
    document.body.innerHTML = ''
  })

  it('prefills titles from file names and shows the limit', async () => {
    await setup([file('Urlaub_am_Meer.mp4', 'video/mp4'), file('foto.jpg', 'image/jpeg')])
    const titles = all('[data-testid="draft-title"]') as HTMLInputElement[]
    expect(titles.map((t) => t.value)).toEqual(['Urlaub am Meer', 'foto'])
    expect(body().textContent).toContain('1 MiB pro Datei')
  })

  it('offers downscaling only when a video is selected', async () => {
    await setup([file('a.png', 'image/png')])
    expect(all('[data-testid="downscale"]')).toHaveLength(0)
    document.body.innerHTML = ''
    await setup([file('a.png', 'image/png'), file('b.mov', 'video/quicktime')])
    expect(all('[data-testid="downscale"]')).toHaveLength(1)
  })

  it('flags files above the limit and leaves them out', async () => {
    await setup([file('big.mp4', 'video/mp4', 1024 * 1024), file('small.jpg', 'image/jpeg')])
    expect(all('[data-testid="too-large"]')).toHaveLength(1)
    expect(body().querySelector('[data-testid="submit"]')?.textContent).toContain(
      '1 Datei hochladen',
    )
  })

  it('applies the lower limit for text files', async () => {
    await setup([file('long.txt', 'text/plain', 2049), file('short.txt', 'text/plain', 2048)])
    const flagged = all('[data-testid="too-large"]')
    expect(flagged).toHaveLength(1)
    expect(flagged[0]?.textContent).toContain('max. 2 KiB')
  })

  it('offers entering text until files are selected', async () => {
    const wrapper = await setup([])
    all('[data-testid="write-text"]')[0]?.click()
    expect(wrapper.emitted('writeText')).toHaveLength(1)
    wrapper.vm.addFiles([file('a.png', 'image/png')])
    await nextTick()
    expect(all('[data-testid="write-text"]')).toHaveLength(0)
  })

  it('enqueues every valid file with its options', async () => {
    const jobs = useJobsStore()
    const enqueue = vi.spyOn(jobs, 'enqueue').mockImplementation(() => {})
    const wrapper = await setup([file('clip.mp4', 'video/mp4'), file('bild.png', 'image/png')])

    const sizes = all('[data-testid="downscale"] label')
    expect(sizes.map((l) => l.textContent?.trim())).toEqual(['Original', '1080p', '720p'])
    expect(sizes[0]?.querySelector('input')?.checked).toBe(true)
    sizes[1]?.querySelector('input')?.click()
    await nextTick()
    body().querySelector<HTMLButtonElement>('[data-testid="submit"]')?.click()
    await flushPromises()

    expect(enqueue).toHaveBeenCalledTimes(2)
    expect(enqueue.mock.calls[0]?.[0]).toMatchObject({
      title: 'clip',
      downscale: 1080,
      tags: {},
    })
    expect(enqueue.mock.calls[0]?.[1]).toBe('video')
    expect(enqueue.mock.calls[1]?.[0]).toMatchObject({
      title: 'bild',
      downscale: null,
    })
    expect(wrapper.props('open')).toBe(false)
  })
})
