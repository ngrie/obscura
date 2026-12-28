import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { useJobsStore } from '@/stores/jobs'
import { useVaultStore } from '@/stores/vault'
import TextDialog from './TextDialog.vue'

const find = <T extends HTMLElement>(id: string) =>
  document.body.querySelector<T>(`[data-testid="${id}"]`)

async function setup() {
  const wrapper = mount(TextDialog, {
    props: { open: true, 'onUpdate:open': (v: boolean) => void wrapper.setProps({ open: v }) },
    attachTo: document.body,
  })
  await flushPromises()
  return wrapper
}

async function fill(id: string, value: string) {
  const el = find<HTMLInputElement | HTMLTextAreaElement>(id)!
  el.value = value
  el.dispatchEvent(new Event('input'))
  await flushPromises()
}

async function click(id: string) {
  find(id)!.click()
  await flushPromises()
}

describe('TextDialog', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    useVaultStore().status = {
      initialized: true,
      authenticated: true,
      recovered: false,
      max_upload_bytes: 1024 * 1024,
      max_text_bytes: 10,
      min_password_length: 8,
    }
  })
  afterEach(() => {
    document.body.innerHTML = ''
  })

  it('enqueues the entered text as a file', async () => {
    const enqueue = vi.spyOn(useJobsStore(), 'enqueue').mockImplementation(() => {})
    const wrapper = await setup()
    await fill('text-title', ' Notiz ')
    await fill('text-content', 'a\n  ü\n')
    await click('text-submit')

    const [params, kind] = enqueue.mock.calls[0]!
    expect(kind).toBe('text')
    expect(params).toMatchObject({ title: 'Notiz', tags: {}, downscale: null })
    expect(await params.file.text()).toBe('a\n  ü\n')
    expect(wrapper.props('open')).toBe(false)
  })

  it('falls back to the first line as title', async () => {
    const enqueue = vi.spyOn(useJobsStore(), 'enqueue').mockImplementation(() => {})
    await setup()
    await fill('text-content', '\nEins\nZwei')
    await click('text-submit')
    expect(enqueue.mock.calls[0]?.[0].title).toBe('Eins')
  })

  it('rejects blank text and measures the limit in bytes', async () => {
    await setup()
    const submit = find<HTMLButtonElement>('text-submit')!
    await fill('text-content', ' \n ')
    expect(submit.disabled).toBe(true)
    await fill('text-content', 'ü'.repeat(5))
    expect(submit.disabled).toBe(false)
    await fill('text-content', 'ü'.repeat(6))
    expect(submit.disabled).toBe(true)
    expect(find('text-too-large')).not.toBeNull()
  })

  it('asks before discarding input', async () => {
    const wrapper = await setup()
    await fill('text-content', 'abc')
    await click('text-cancel')
    expect(wrapper.props('open')).toBe(true)
    await click('text-discard')
    expect(wrapper.props('open')).toBe(false)

    await wrapper.setProps({ open: true })
    await flushPromises()
    expect(find<HTMLTextAreaElement>('text-content')?.value).toBe('')
    await click('text-cancel')
    expect(wrapper.props('open')).toBe(false)
  })
})
