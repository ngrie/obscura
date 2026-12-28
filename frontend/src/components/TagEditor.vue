<script setup lang="ts">
import { Plus, X } from '@lucide/vue'
import { nextTick, ref, watch } from 'vue'
import type { Tags } from '@/api'
import AutocompleteInput from '@/components/AutocompleteInput.vue'
import { Button } from '@/components/ui/button'
import { t } from '@/i18n'

const model = defineModel<Tags>({ required: true })
const props = withDefaults(defineProps<{ known?: Record<string, string[]> }>(), {
  known: () => ({}),
})

interface Row {
  id: number
  key: string
  values: string[]
  draft: string
}

const maxKeyLength = 64
const maxValueLength = 200
let nextId = 1
const rows = ref<Row[]>([])
type InputRef = InstanceType<typeof AutocompleteInput>
const valueInputs = new Map<number, InputRef>()
const keyInputs = new Map<number, InputRef>()

/** Trimmed, merged and without empty keys or values. */
function normalize(list: Row[]): Tags {
  const out: Tags = {}
  for (const r of list) {
    const key = r.key.trim()
    if (!key) continue
    const values = [...r.values, r.draft].map((v) => v.trim()).filter(Boolean)
    if (values.length === 0) continue
    const merged = out[key] ?? []
    for (const v of values) if (!merged.includes(v)) merged.push(v)
    out[key] = merged
  }
  return out
}

const same = (a: Tags, b: Tags) => JSON.stringify(a) === JSON.stringify(b)

function fromModel(tags: Tags) {
  rows.value = Object.entries(tags).map(([key, values]) => ({
    id: nextId++,
    key,
    values: [...values],
    draft: '',
  }))
}

watch(
  model,
  (tags) => {
    if (!same(tags, normalize(rows.value))) fromModel(tags)
  },
  { immediate: true, deep: true },
)

watch(
  rows,
  (list) => {
    const next = normalize(list)
    if (!same(next, model.value)) model.value = next
  },
  { deep: true },
)

async function addRow() {
  const row: Row = { id: nextId++, key: '', values: [], draft: '' }
  rows.value.push(row)
  await nextTick()
  keyInputs.get(row.id)?.focus()
}

function removeRow(id: number) {
  rows.value = rows.value.filter((r) => r.id !== id)
}

function commitDraft(row: Row, value = row.draft) {
  const v = value.trim()
  if (v && !row.values.includes(v)) row.values.push(v)
  row.draft = ''
}

function onValueKey(row: Row, e: KeyboardEvent) {
  if (e.key === 'Tab' && row.draft.trim()) {
    commitDraft(row)
  } else if (e.key === 'Backspace' && row.draft === '' && row.values.length > 0) {
    row.values.pop()
  }
}

/** Commas separate values, whether typed, pasted or inserted otherwise. */
function onDraftInput(row: Row, value: string) {
  if (!value.includes(',')) return
  const parts = value.split(',')
  const rest = parts.pop() ?? ''
  for (const part of parts) commitDraft(row, part)
  row.draft = rest
}

function focusValue(row: Row) {
  valueInputs.get(row.id)?.focus()
}

function setRef(map: Map<number, InputRef>, id: number, el: unknown) {
  if (el) map.set(id, el as InputRef)
  else map.delete(id)
}

const usedKeys = () => rows.value.map((r) => r.key.trim()).filter(Boolean)
const knownKeys = () => Object.keys(props.known)
</script>

<template>
  <div class="space-y-2">
    <div
      v-for="row in rows"
      :key="row.id"
      class="group/row flex flex-col gap-2 rounded-lg border border-white/[0.07] bg-white/[0.02] p-2 transition-colors focus-within:border-primary/40 sm:flex-row sm:items-start"
      data-testid="tag-row"
    >
      <AutocompleteInput
        :ref="(el) => setRef(keyInputs, row.id, el)"
        v-model="row.key"
        :suggestions="knownKeys()"
        :exclude="usedKeys()"
        :maxlength="maxKeyLength"
        :placeholder="t('tags.category')"
        :aria-label="t('tags.category')"
        class="sm:w-40 sm:shrink-0"
        input-class="h-8 rounded-md bg-white/[0.04] px-2.5 text-sm font-medium"
        data-testid="tag-key"
        @commit="focusValue(row)"
      />
      <div class="flex min-w-0 flex-1 flex-wrap items-center gap-1.5" @click="focusValue(row)">
        <span
          v-for="(v, i) in row.values"
          :key="v"
          class="inline-flex max-w-full items-center gap-1 rounded-full bg-primary/12 py-0.5 pr-1 pl-2.5 text-xs text-foreground"
          data-testid="tag-value"
        >
          <span class="truncate">{{ v }}</span>
          <button
            type="button"
            class="flex size-4 items-center justify-center rounded-full text-foreground/60 hover:bg-white/10 hover:text-foreground"
            :aria-label="t('tags.removeValue', { value: v })"
            @click.stop="row.values.splice(i, 1)"
          >
            <X class="size-3" />
          </button>
        </span>
        <AutocompleteInput
          :ref="(el) => setRef(valueInputs, row.id, el)"
          v-model="row.draft"
          :suggestions="known[row.key.trim()] ?? []"
          :exclude="row.values"
          keep-open
          :maxlength="maxValueLength"
          :placeholder="row.values.length ? '' : t('tags.values')"
          :aria-label="t('tags.addValue')"
          class="min-w-28 flex-1"
          input-class="h-7 px-1 text-sm"
          data-testid="tag-input"
          @commit="(v: string) => commitDraft(row, v)"
          @keydown="(e: KeyboardEvent) => onValueKey(row, e)"
          @update:model-value="(v: string) => onDraftInput(row, v)"
          @blur="commitDraft(row)"
        />
      </div>
      <button
        type="button"
        class="flex size-8 shrink-0 items-center justify-center self-end rounded-md text-muted-foreground transition-colors hover:bg-white/5 hover:text-foreground sm:self-start"
        :aria-label="t('tags.removeCategory')"
        data-testid="tag-remove"
        @click="removeRow(row.id)"
      >
        <X class="size-4" />
      </button>
    </div>
    <Button
      type="button"
      variant="ghost"
      size="sm"
      class="text-muted-foreground"
      data-testid="tag-add"
      @click="addRow"
    >
      <Plus />
      {{ t('tags.addCategory') }}
    </Button>
  </div>
</template>
