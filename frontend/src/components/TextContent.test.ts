import { flushPromises, mount } from '@vue/test-utils'
import { afterEach, describe, expect, it, vi } from 'vitest'
import TextContent from './TextContent.vue'

describe('TextContent', () => {
  afterEach(() => vi.unstubAllGlobals())

  it('shows markup literally and keeps whitespace', async () => {
    const source = '\n<b>hi</b>\n  <script>alert(1)</' + 'script>\n'
    vi.stubGlobal(
      'fetch',
      vi.fn(() => Promise.resolve(new Response(source))),
    )
    const wrapper = mount(TextContent, { props: { id: 'a' } })
    await flushPromises()
    const pre = wrapper.get('[data-testid="text-content"]').element
    expect(pre.textContent).toBe(source)
    expect(pre.children).toHaveLength(0)
  })

  it('ignores a response that arrives after switching items', async () => {
    const pending = new Map<string, (r: Response) => void>()
    vi.stubGlobal(
      'fetch',
      vi.fn((url: string) => new Promise<Response>((resolve) => pending.set(url, resolve))),
    )
    const wrapper = mount(TextContent, { props: { id: 'a' } })
    await wrapper.setProps({ id: 'b' })
    pending.get('/api/media/b/content')?.(new Response('second'))
    await flushPromises()
    pending.get('/api/media/a/content')?.(new Response('first'))
    await flushPromises()
    expect(wrapper.text()).toBe('second')
  })

  it('reports a failed request', async () => {
    vi.stubGlobal(
      'fetch',
      vi.fn(() => Promise.resolve(new Response('{"error":"not_found"}', { status: 404 }))),
    )
    const wrapper = mount(TextContent, { props: { id: 'a' } })
    await flushPromises()
    expect(wrapper.emitted('error')).toHaveLength(1)
  })
})
