import { mount } from '@vue/test-utils'
import { describe, expect, it } from 'vitest'
import { nextTick, ref } from 'vue'
import type { Tags } from '@/api'
import TagEditor from './TagEditor.vue'

function setup(initial: Tags = {}, known: Record<string, string[]> = {}) {
  const model = ref<Tags>(initial)
  const wrapper = mount(TagEditor, {
    props: {
      modelValue: model.value,
      'onUpdate:modelValue': (v: Tags) => {
        model.value = v
        void wrapper.setProps({ modelValue: v })
      },
      known,
    },
    attachTo: document.body,
  })
  return { wrapper, model }
}

describe('TagEditor', () => {
  it('renders one row per category with its values', () => {
    const { wrapper } = setup({ genre: ['Doku', 'Natur'], jahr: ['2024'] })
    const rows = wrapper.findAll('[data-testid="tag-row"]')
    expect(rows).toHaveLength(2)
    expect(rows[0]?.findAll('[data-testid="tag-value"]').map((v) => v.text())).toEqual([
      'Doku',
      'Natur',
    ])
  })

  it('adds a category with values via Enter and commas', async () => {
    const { wrapper, model } = setup()
    await wrapper.get('[data-testid="tag-add"]').trigger('click')
    await wrapper.get('input[data-testid="tag-key"]').setValue('  person ')
    const input = wrapper.get('input[data-testid="tag-input"]')
    await input.setValue('Alice')
    await input.trigger('keydown', { key: 'Enter' })
    await input.setValue('Bob, Carol,')
    await nextTick()
    expect(model.value).toEqual({ person: ['Alice', 'Bob', 'Carol'] })
  })

  it('removes the last value with Backspace in an empty input', async () => {
    const { wrapper, model } = setup({ genre: ['A', 'B'] })
    await wrapper.get('input[data-testid="tag-input"]').trigger('keydown', { key: 'Backspace' })
    expect(model.value).toEqual({ genre: ['A'] })
  })

  it('removes values and whole categories', async () => {
    const { wrapper, model } = setup({ genre: ['A', 'B'], jahr: ['2024'] })
    await wrapper.get('[data-testid="tag-value"] button').trigger('click')
    expect(model.value).toEqual({ genre: ['B'], jahr: ['2024'] })
    await wrapper.findAll('[data-testid="tag-remove"]')[1]?.trigger('click')
    expect(model.value).toEqual({ genre: ['B'] })
  })

  it('merges duplicate categories and ignores empty ones', async () => {
    const { wrapper, model } = setup({ genre: ['A'] })
    await wrapper.get('[data-testid="tag-add"]').trigger('click')
    expect(model.value).toEqual({ genre: ['A'] })
    const keys = wrapper.findAll('input[data-testid="tag-key"]')
    await keys[1]?.setValue('genre')
    const inputs = wrapper.findAll('input[data-testid="tag-input"]')
    await inputs[1]?.setValue('A,B,')
    expect(model.value).toEqual({ genre: ['A', 'B'] })
  })

  it('suggests known values for the category', async () => {
    const { wrapper, model } = setup({ genre: ['Doku'] }, { genre: ['Doku', 'Drama', 'Natur'] })
    const input = wrapper.get('input[data-testid="tag-input"]')
    await input.trigger('focus')
    await input.setValue('dr')
    const options = wrapper.findAll('[role="option"]')
    expect(options.map((o) => o.text())).toEqual(['Drama'])
    await options[0]?.trigger('mousedown')
    expect(model.value).toEqual({ genre: ['Doku', 'Drama'] })
  })

  it('keeps the remaining suggestions open after choosing one', async () => {
    const { wrapper, model } = setup({ genre: ['Doku'] }, { genre: ['Doku', 'Drama', 'Natur'] })
    const input = wrapper.get('input[data-testid="tag-input"]')
    const options = () => wrapper.findAll('[role="option"]').map((o) => o.text())
    await input.trigger('focus')
    await input.setValue('dr')
    await input.trigger('keydown', { key: 'ArrowDown' })
    await input.trigger('keydown', { key: 'Enter' })
    expect(model.value).toEqual({ genre: ['Doku', 'Drama'] })
    expect(input.attributes('aria-expanded')).toBe('true')
    expect(options()).toEqual(['Natur'])
    await input.trigger('blur')
    expect(input.attributes('aria-expanded')).toBe('false')
  })

  it('suggests known categories that are not used yet', async () => {
    const { wrapper } = setup({ genre: ['A'] }, { genre: ['A'], jahr: ['2024'], person: ['X'] })
    await wrapper.get('[data-testid="tag-add"]').trigger('click')
    const key = wrapper.findAll('input[data-testid="tag-key"]')[1]
    await key?.trigger('focus')
    const row = wrapper.findAll('[data-testid="tag-row"]')[1]
    const keyList = row?.findAll('[role="listbox"]')[0]
    expect(keyList?.findAll('[role="option"]').map((o) => o.text())).toEqual(['jahr', 'person'])
  })
})
