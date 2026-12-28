<script setup lang="ts">
import { computed, ref, useId } from 'vue'
import { cn } from 'cn'

const model = defineModel<string>({ required: true })
const props = withDefaults(
  defineProps<{
    suggestions: string[]
    /** Values hidden from the list, e.g. those already chosen. */
    exclude?: string[]
    class?: string
    inputClass?: string
    maxItems?: number
    /** Keeps the list open after a commit, for inputs that collect several values. */
    keepOpen?: boolean
  }>(),
  { exclude: () => [], maxItems: 8 },
)
const emit = defineEmits<{
  /** Fired for Enter (with or without a highlighted suggestion) and for clicks. */
  commit: [value: string]
  keydown: [event: KeyboardEvent]
}>()
defineOptions({ inheritAttrs: false })

const open = ref(false)
const active = ref(-1)
const input = ref<HTMLInputElement>()
const listId = useId()

const matches = computed(() => {
  const q = model.value.trim().toLocaleLowerCase('de')
  const excluded = new Set(props.exclude)
  const pool = props.suggestions.filter((s) => !excluded.has(s))
  if (!q) return pool.slice(0, props.maxItems)
  const starts: string[] = []
  const contains: string[] = []
  for (const s of pool) {
    const l = s.toLocaleLowerCase('de')
    if (l === q) continue
    if (l.startsWith(q)) starts.push(s)
    else if (l.includes(q)) contains.push(s)
  }
  return [...starts, ...contains].slice(0, props.maxItems)
})
const showList = computed(() => open.value && matches.value.length > 0)

function choose(value: string) {
  model.value = value
  if (!props.keepOpen) open.value = false
  active.value = -1
  emit('commit', value)
}

function onKeydown(e: KeyboardEvent) {
  if (e.key === 'ArrowDown' && matches.value.length > 0) {
    e.preventDefault()
    open.value = true
    active.value = (active.value + 1) % matches.value.length
    return
  }
  if (e.key === 'ArrowUp' && matches.value.length > 0) {
    e.preventDefault()
    open.value = true
    active.value = active.value <= 0 ? matches.value.length - 1 : active.value - 1
    return
  }
  if (e.key === 'Enter') {
    e.preventDefault()
    const pick = showList.value && active.value >= 0 ? matches.value[active.value] : undefined
    choose(pick ?? model.value)
    return
  }
  if (e.key === 'Escape' && showList.value) {
    e.preventDefault()
    e.stopPropagation()
    open.value = false
    return
  }
  emit('keydown', e)
}

function onInput() {
  open.value = true
  active.value = -1
}

defineExpose({ focus: () => input.value?.focus() })
</script>

<template>
  <div :class="cn('relative', props.class)">
    <input
      ref="input"
      v-model="model"
      v-bind="$attrs"
      type="text"
      autocomplete="off"
      spellcheck="false"
      role="combobox"
      :aria-expanded="showList"
      :aria-controls="listId"
      :aria-activedescendant="active >= 0 ? `${listId}-${active}` : undefined"
      :class="
        cn('w-full bg-transparent outline-none placeholder:text-muted-foreground/70', inputClass)
      "
      @focus="open = true"
      @blur="open = false"
      @input="onInput"
      @keydown="onKeydown"
    />
    <ul
      v-show="showList"
      :id="listId"
      role="listbox"
      class="absolute top-full left-0 z-50 mt-1.5 max-h-56 min-w-full overflow-y-auto rounded-md border bg-popover p-1 text-sm shadow-xl shadow-black/40"
    >
      <li
        v-for="(m, i) in matches"
        :id="`${listId}-${i}`"
        :key="m"
        role="option"
        :aria-selected="i === active"
        class="cursor-pointer truncate rounded-sm px-2 py-1.5 whitespace-nowrap"
        :class="i === active ? 'bg-accent text-foreground' : 'text-foreground/85 hover:bg-white/5'"
        @mousedown.prevent="choose(m)"
      >
        {{ m }}
      </li>
    </ul>
  </div>
</template>
