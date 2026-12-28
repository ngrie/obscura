<script setup lang="ts">
import { CloudUpload, Upload, X } from '@lucide/vue'
import { computed, ref, watch } from 'vue'
import type { Downscale, Kind, Tags } from '@/api'
import KindIcon from '@/components/KindIcon.vue'
import TagEditor from '@/components/TagEditor.vue'
import { Button } from '@/components/ui/button'
import {
  Dialog,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogScrollContent,
  DialogTitle,
} from '@/components/ui/dialog'
import { t } from '@/i18n'
import { exceededUploadLimit, guessKind, textExtensions, titleFromFileName } from '@/lib/files'
import { formatBytes } from '@/lib/format'
import { useCatalogStore } from '@/stores/catalog'
import { useJobsStore } from '@/stores/jobs'
import { useVaultStore } from '@/stores/vault'

const open = defineModel<boolean>('open', { required: true })
const emit = defineEmits<{ writeText: [] }>()

interface Draft {
  id: number
  file: File
  kind: Kind | null
  title: string
}

const vault = useVaultStore()
const catalog = useCatalogStore()
const jobs = useJobsStore()

let nextId = 1
const drafts = ref<Draft[]>([])
const tags = ref<Tags>({})
const downscale = ref<Downscale | null>(null)
const downscaleOptions: (Downscale | null)[] = [null, 1080, 720]
const dragging = ref(false)
const fileInput = ref<HTMLInputElement>()

const accept = [
  'video/*,image/jpeg,image/png,image/webp,image/avif,image/gif,.mkv,.mov,.avi,.wmv,.flv,.ts,.m2ts,.mts',
  'text/*',
  ...textExtensions.map((ext) => `.${ext}`),
].join(',')

const maxBytes = computed(() => vault.maxUploadBytes)
const exceededLimit = (d: Draft) => exceededUploadLimit(d.kind, d.file.size, vault)
const hasVideo = computed(() => drafts.value.some((d) => d.kind === 'video'))
const valid = computed(() => drafts.value.filter((d) => !exceededLimit(d)))

watch(open, (isOpen) => {
  if (!isOpen) reset()
})

function reset() {
  drafts.value = []
  tags.value = {}
  downscale.value = null
  dragging.value = false
}

function addFiles(files: Iterable<File>) {
  for (const file of files) {
    drafts.value.push({
      id: nextId++,
      file,
      kind: guessKind(file),
      title: titleFromFileName(file.name),
    })
  }
}

function onPick(e: Event) {
  const input = e.target as HTMLInputElement
  if (input.files) addFiles(input.files)
  input.value = ''
}

function onDrop(e: DragEvent) {
  dragging.value = false
  if (e.dataTransfer?.files) addFiles(e.dataTransfer.files)
}

function remove(id: number) {
  drafts.value = drafts.value.filter((d) => d.id !== id)
}

function submit() {
  if (valid.value.length === 0) return
  for (const d of valid.value) {
    jobs.enqueue(
      {
        file: d.file,
        title: d.title.trim(),
        tags: { ...tags.value },
        downscale: d.kind === 'video' ? downscale.value : null,
      },
      d.kind,
    )
  }
  open.value = false
}

defineExpose({ addFiles })
</script>

<template>
  <Dialog v-model:open="open">
    <DialogScrollContent class="gap-5 sm:max-w-2xl" @dragover.prevent @drop.prevent="onDrop">
      <DialogHeader>
        <DialogTitle>{{ t('upload.title') }}</DialogTitle>
        <DialogDescription>
          {{ t('upload.hint', { max: maxBytes > 0 ? formatBytes(maxBytes) : '–' }) }}
        </DialogDescription>
      </DialogHeader>

      <button
        type="button"
        class="flex flex-col items-center justify-center gap-2 rounded-xl border border-dashed px-6 text-center transition-colors duration-150 outline-none focus-visible:ring-3 focus-visible:ring-ring"
        :class="[
          dragging
            ? 'border-primary/70 bg-primary/10'
            : 'border-white/15 bg-white/[0.02] hover:border-white/25 hover:bg-white/[0.04]',
          drafts.length ? 'py-5' : 'py-12',
        ]"
        data-testid="dropzone"
        @click="fileInput?.click()"
        @dragenter.prevent="dragging = true"
        @dragleave.prevent="dragging = false"
      >
        <CloudUpload class="size-7 text-primary/80" />
        <span class="text-sm font-medium">{{ t('upload.drop') }}</span>
        <span v-if="!drafts.length" class="text-xs text-muted-foreground">{{
          t('upload.multiple')
        }}</span>
      </button>
      <input
        ref="fileInput"
        type="file"
        multiple
        :accept="accept"
        class="hidden"
        data-testid="file-input"
        @change="onPick"
      />
      <Button
        v-if="!drafts.length"
        variant="link"
        size="sm"
        class="justify-self-center text-muted-foreground hover:text-foreground"
        data-testid="write-text"
        @click="emit('writeText')"
      >
        {{ t('upload.writeText') }}
      </Button>

      <ul v-if="drafts.length" class="space-y-2">
        <li
          v-for="d in drafts"
          :key="d.id"
          class="rounded-lg border border-white/[0.07] bg-white/[0.02] p-3"
          :class="exceededLimit(d) ? 'border-destructive/40' : ''"
          data-testid="draft"
        >
          <div class="flex items-center gap-3">
            <span
              class="flex size-9 shrink-0 items-center justify-center rounded-md bg-white/5 text-muted-foreground"
            >
              <KindIcon :kind="d.kind" class="size-4" />
            </span>
            <div class="min-w-0 flex-1">
              <input
                v-model="d.title"
                type="text"
                maxlength="500"
                :placeholder="t('common.title')"
                :aria-label="t('common.title')"
                class="h-8 w-full rounded-md border border-transparent bg-transparent px-2 text-sm font-medium transition-colors outline-none hover:border-white/10 focus:border-primary/50 focus:bg-white/[0.03]"
                data-testid="draft-title"
              />
              <p class="truncate px-2 text-xs text-muted-foreground">
                {{ formatBytes(d.file.size) }}
                <template v-if="!d.kind"> · {{ t('upload.unknownFormat') }}</template>
                <span v-if="exceededLimit(d)" class="text-destructive" data-testid="too-large">
                  · {{ t('upload.tooLarge', { max: formatBytes(exceededLimit(d)) }) }}
                </span>
              </p>
            </div>
            <button
              type="button"
              class="flex size-8 shrink-0 items-center justify-center rounded-md text-muted-foreground transition-colors hover:bg-white/5 hover:text-foreground"
              :aria-label="t('upload.removeFile')"
              @click="remove(d.id)"
            >
              <X class="size-4" />
            </button>
          </div>
        </li>
      </ul>

      <section v-if="drafts.length" class="space-y-2">
        <h3 class="text-sm font-medium">
          {{ t('media.tags') }}
          <span class="font-normal text-muted-foreground">· {{ t('upload.forAllFiles') }}</span>
        </h3>
        <TagEditor v-model="tags" :known="catalog.knownTags" />
      </section>

      <fieldset v-if="hasVideo" data-testid="downscale">
        <legend class="mb-2 text-sm font-medium">
          {{ t('upload.videoSize') }}
          <span class="font-normal text-muted-foreground">· {{ t('upload.videoSizeHint') }}</span>
        </legend>
        <div class="inline-flex gap-1 rounded-lg border border-white/[0.07] bg-white/[0.02] p-1">
          <label
            v-for="edge in downscaleOptions"
            :key="edge ?? 'original'"
            class="relative cursor-pointer rounded-md px-3 py-1.5 text-sm text-muted-foreground transition-colors hover:text-foreground has-checked:bg-primary/15 has-checked:text-foreground has-focus-visible:ring-3 has-focus-visible:ring-ring"
          >
            <input
              v-model="downscale"
              type="radio"
              name="downscale"
              :value="edge"
              class="sr-only"
            />
            {{ edge ? `${edge}p` : t('upload.originalSize') }}
          </label>
        </div>
      </fieldset>

      <DialogFooter class="gap-2">
        <Button variant="ghost" @click="open = false">{{ t('common.cancel') }}</Button>
        <Button :disabled="valid.length === 0" data-testid="submit" @click="submit">
          <Upload />
          {{ t('upload.submit', valid.length) }}
        </Button>
      </DialogFooter>
    </DialogScrollContent>
  </Dialog>
</template>
