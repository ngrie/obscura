<script setup lang="ts">
import {
  ArrowLeft,
  Calendar,
  ChevronLeft,
  ChevronRight,
  Clock,
  HardDrive,
  ImagePlus,
  LoaderCircle,
  Maximize,
  Pencil,
  Trash2,
} from '@lucide/vue'
import { onKeyStroke, useEventListener } from '@vueuse/core'
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { contentUrl, type Tags } from '@/api'
import { errorText } from '@/api/errors'
import KindIcon from '@/components/KindIcon.vue'
import TagEditor from '@/components/TagEditor.vue'
import TextContent from '@/components/TextContent.vue'
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from '@/components/ui/alert-dialog'
import { Button } from '@/components/ui/button'
import { useToast } from '@/composables/useToast'
import { t } from '@/i18n'
import {
  displayTitle,
  formatBytes,
  formatDateTime,
  formatDuration,
  formatResolution,
} from '@/lib/format'
import { useCatalogStore } from '@/stores/catalog'

const route = useRoute()
const router = useRouter()
const catalog = useCatalogStore()
const toast = useToast()

const root = ref<HTMLElement>()
const id = computed(() => String(route.params.id ?? ''))
const item = computed(() => catalog.byId(id.value))

/** Browsing follows the current library selection, or everything if the item is filtered out. */
const sequence = computed(() => {
  const inResults = catalog.results.some((i) => i.id === id.value)
  return inResults ? catalog.results : [...catalog.items]
})
const index = computed(() => sequence.value.findIndex((i) => i.id === id.value))
const prev = computed(() => (index.value > 0 ? sequence.value[index.value - 1] : undefined))
const next = computed(() =>
  index.value >= 0 && index.value < sequence.value.length - 1
    ? sequence.value[index.value + 1]
    : undefined,
)

const editing = ref(false)
const editTitle = ref('')
const editTags = ref<Tags>({})
const saving = ref(false)
const video = ref<HTMLVideoElement>()
/** Until playback or seeking starts, the player shows the poster, not a frame. */
const frameVisible = ref(false)
const savingThumb = ref(false)
const confirmDelete = ref(false)
const deleting = ref(false)
const zoomed = ref(false)
const zoomLayer = ref<HTMLElement>()
const mediaError = ref(false)
const backdropLoaded = ref(false)

const aspect = computed(() => {
  const i = item.value
  return i && i.width > 0 && i.height > 0 ? i.width / i.height : 16 / 9
})
const frameStyle = computed(() =>
  item.value?.kind === 'text'
    ? { maxWidth: '56rem' }
    : {
        aspectRatio: String(aspect.value),
        maxWidth: `min(100%, calc(72dvh * ${aspect.value}))`,
      },
)
const tagEntries = computed(() => Object.entries(item.value?.tags ?? {}))

watch(id, () => {
  root.value?.scrollTo({ top: 0 })
  editing.value = false
  zoomed.value = false
  mediaError.value = false
  backdropLoaded.value = false
  frameVisible.value = false
})

onMounted(() => {
  document.documentElement.classList.add('overflow-hidden')
  void nextTick(() => root.value?.focus({ preventScroll: true }))
})
onBeforeUnmount(() => document.documentElement.classList.remove('overflow-hidden'))

function close() {
  const back = (window.history.state as { back?: unknown } | null)?.back
  if (typeof back === 'string' && !back.startsWith('/media/') && !back.startsWith('/login')) {
    router.back()
  } else {
    void router.push({ name: 'library' })
  }
}

function go(target: { id: string } | undefined) {
  if (target) void router.replace({ name: 'media', params: { id: target.id } })
}

function startEdit() {
  if (!item.value) return
  editTitle.value = item.value.title
  editTags.value = structuredClone(item.value.tags ?? {})
  editing.value = true
}

async function save() {
  if (!item.value || saving.value) return
  saving.value = true
  try {
    await catalog.update(item.value.id, { title: editTitle.value.trim(), tags: editTags.value })
    editing.value = false
  } catch (err) {
    toast.error(t('media.saveFailed', { error: errorText(err) }))
  } finally {
    saving.value = false
  }
}

async function useCurrentFrame() {
  if (!item.value || !video.value || savingThumb.value) return
  savingThumb.value = true
  try {
    await catalog.setThumb(item.value.id, video.value.currentTime)
    toast.info(t('media.thumbnailUpdated'))
  } catch (err) {
    toast.error(t('media.thumbnailFailed', { error: errorText(err) }))
  } finally {
    savingThumb.value = false
  }
}

async function remove() {
  if (!item.value) return
  const target = next.value ?? prev.value
  deleting.value = true
  try {
    await catalog.remove(item.value.id)
    confirmDelete.value = false
    toast.info(t('media.deleted'))
    if (target) go(target)
    else void router.push({ name: 'library' })
  } catch (err) {
    toast.error(t('media.deleteFailed', { error: errorText(err) }))
  } finally {
    deleting.value = false
  }
}

async function zoomAt(e: MouseEvent) {
  const box = (e.currentTarget as HTMLElement).getBoundingClientRect()
  const fx = (e.clientX - box.left) / box.width
  const fy = (e.clientY - box.top) / box.height
  zoomed.value = true
  await nextTick()
  const layer = zoomLayer.value
  const img = layer?.querySelector('img')
  if (!layer || !img) return
  const center = () => {
    layer.scrollLeft = fx * img.offsetWidth - layer.clientWidth / 2
    layer.scrollTop = fy * img.offsetHeight - layer.clientHeight / 2
  }
  if (img.complete) center()
  else img.addEventListener('load', center, { once: true })
}

function filterBy(key: string, value: string) {
  catalog.focusTag(key, value)
  void router.push({ name: 'library' })
}

function blocksShortcuts(target: EventTarget | null) {
  return (
    target instanceof HTMLElement &&
    (target.isContentEditable || ['INPUT', 'TEXTAREA', 'SELECT', 'VIDEO'].includes(target.tagName))
  )
}

useEventListener(window, 'keydown', (e: KeyboardEvent) => {
  if (confirmDelete.value || e.defaultPrevented || e.altKey || e.ctrlKey || e.metaKey) return
  if (e.key === 'Escape') {
    if (zoomed.value) zoomed.value = false
    else if (editing.value) editing.value = false
    else close()
    e.preventDefault()
    return
  }
  if (editing.value || zoomed.value || blocksShortcuts(e.target)) return
  if (e.key === 'ArrowLeft') go(prev.value)
  else if (e.key === 'ArrowRight') go(next.value)
})

onKeyStroke('Enter', (e) => {
  if (editing.value && (e.ctrlKey || e.metaKey)) void save()
})
</script>

<template>
  <div
    ref="root"
    role="dialog"
    aria-modal="true"
    :aria-label="item ? displayTitle(item) : t('media.fallbackLabel')"
    tabindex="-1"
    class="fixed inset-0 z-40 overflow-y-auto bg-background outline-none"
  >
    <div class="pointer-events-none fixed inset-0 overflow-hidden" aria-hidden="true">
      <img
        v-if="item && item.kind !== 'text'"
        :key="item.id"
        :src="catalog.thumbSrc(item.id)"
        alt=""
        class="size-full scale-125 object-cover blur-3xl saturate-150 transition-opacity duration-500"
        :class="backdropLoaded ? 'opacity-60' : 'opacity-0'"
        @load="backdropLoaded = true"
      />
      <div
        class="absolute inset-0 bg-gradient-to-b from-black/40 via-background/60 to-background"
      />
    </div>

    <div class="relative min-h-full">
      <header class="sticky top-0 z-10 flex h-14 items-center gap-2 px-3 sm:px-5">
        <Button
          variant="ghost"
          size="sm"
          class="bg-black/30 text-foreground/90 backdrop-blur hover:bg-black/50"
          @click="close"
        >
          <ArrowLeft />
          <span class="hidden sm:inline">{{ t('media.library') }}</span>
        </Button>
        <div class="ml-auto flex items-center gap-1 rounded-full bg-black/30 p-0.5 backdrop-blur">
          <Button
            variant="ghost"
            size="icon-sm"
            class="rounded-full"
            :disabled="!prev"
            :aria-label="t('media.previous')"
            @click="go(prev)"
          >
            <ChevronLeft />
          </Button>
          <span v-if="index >= 0" class="px-1 text-xs text-muted-foreground tabular-nums">
            {{ index + 1 }} / {{ sequence.length }}
          </span>
          <Button
            variant="ghost"
            size="icon-sm"
            class="rounded-full"
            :disabled="!next"
            :aria-label="t('media.next')"
            @click="go(next)"
          >
            <ChevronRight />
          </Button>
        </div>
      </header>

      <div v-if="!catalog.loaded" class="flex h-[60dvh] items-center justify-center">
        <LoaderCircle class="size-6 animate-spin text-muted-foreground" />
      </div>

      <div
        v-else-if="!item"
        class="flex h-[60dvh] flex-col items-center justify-center gap-4 text-center"
      >
        <p class="text-lg font-medium">{{ t('media.notFound') }}</p>
        <p class="text-sm text-muted-foreground">{{ t('media.notFoundHint') }}</p>
        <Button variant="outline" @click="router.push({ name: 'library' })">{{
          t('media.toLibrary')
        }}</Button>
      </div>

      <template v-else>
        <div class="flex justify-center px-3 pt-2 sm:px-6">
          <div
            class="relative w-full overflow-hidden rounded-xl bg-black/60 shadow-2xl ring-1 shadow-black/60 ring-white/[0.06]"
            :style="frameStyle"
          >
            <video
              v-if="item.kind === 'video'"
              ref="video"
              :key="item.id"
              :src="contentUrl(item.id)"
              :poster="catalog.thumbSrc(item.id)"
              controls
              preload="metadata"
              playsinline
              class="size-full bg-black object-contain"
              @playing="frameVisible = true"
              @seeked="frameVisible = true"
              @error="mediaError = true"
            />
            <TextContent
              v-else-if="item.kind === 'text'"
              :id="item.id"
              @error="mediaError = true"
            />
            <button
              v-else
              type="button"
              class="group/zoom size-full cursor-zoom-in"
              :aria-label="t('media.zoomIn')"
              @click="zoomAt"
            >
              <img
                :key="item.id"
                :src="contentUrl(item.id)"
                :alt="displayTitle(item)"
                class="size-full object-contain"
                @error="mediaError = true"
              />
              <span
                class="absolute right-3 bottom-3 flex size-8 items-center justify-center rounded-full bg-black/50 text-white/90 opacity-0 backdrop-blur transition-opacity duration-200 group-hover/zoom:opacity-100"
              >
                <Maximize class="size-4" />
              </span>
            </button>
            <div
              v-if="mediaError"
              class="absolute inset-0 flex items-center justify-center bg-black/70 text-sm text-muted-foreground"
            >
              {{ t('media.loadFailed') }}
            </div>
          </div>
        </div>

        <section class="mx-auto max-w-4xl px-4 pt-8 pb-16 sm:px-6">
          <template v-if="!editing">
            <div class="flex flex-col gap-4 sm:flex-row sm:items-start">
              <h1 class="flex-1 text-2xl font-semibold tracking-tight break-words sm:text-3xl">
                {{ displayTitle(item) }}
              </h1>
              <div class="flex shrink-0 gap-2">
                <Button
                  variant="outline"
                  size="sm"
                  class="border-white/10 bg-white/[0.03]"
                  @click="startEdit"
                >
                  <Pencil />
                  {{ t('media.edit') }}
                </Button>
                <Button
                  variant="outline"
                  size="sm"
                  class="border-white/10 bg-white/[0.03] text-destructive hover:text-destructive"
                  @click="confirmDelete = true"
                >
                  <Trash2 />
                  {{ t('common.delete') }}
                </Button>
              </div>
            </div>

            <dl
              class="mt-4 flex flex-wrap items-center gap-x-5 gap-y-2 text-sm text-muted-foreground"
            >
              <div class="flex items-center gap-1.5">
                <dt class="sr-only">{{ t('common.type') }}</dt>
                <KindIcon :kind="item.kind" class="size-4" />
                <dd>
                  {{ t(`kind.${item.kind}`) }}
                  <template v-if="item.kind === 'gif' && item.animated">{{
                    t('media.animated')
                  }}</template>
                </dd>
              </div>
              <div v-if="item.duration_sec > 0" class="flex items-center gap-1.5">
                <dt class="sr-only">{{ t('common.duration') }}</dt>
                <Clock class="size-4" />
                <dd class="tabular-nums">{{ formatDuration(item.duration_sec) }}</dd>
              </div>
              <div v-if="formatResolution(item)" class="flex items-center gap-1.5">
                <dt class="sr-only">{{ t('media.resolution') }}</dt>
                <Maximize class="size-4" />
                <dd class="tabular-nums">{{ formatResolution(item) }}</dd>
              </div>
              <div class="flex items-center gap-1.5">
                <dt class="sr-only">{{ t('media.size') }}</dt>
                <HardDrive class="size-4" />
                <dd>{{ formatBytes(item.size_bytes) }}</dd>
              </div>
              <div class="flex items-center gap-1.5">
                <dt class="sr-only">{{ t('media.added') }}</dt>
                <Calendar class="size-4" />
                <dd>{{ formatDateTime(item.created_at) }}</dd>
              </div>
            </dl>

            <div v-if="tagEntries.length" class="mt-8 space-y-3">
              <div
                v-for="[key, values] in tagEntries"
                :key="key"
                class="flex flex-col gap-1.5 sm:flex-row sm:items-baseline sm:gap-4"
              >
                <span
                  class="w-32 shrink-0 truncate text-[11px] font-semibold tracking-[0.14em] text-muted-foreground uppercase"
                  >{{ key }}</span
                >
                <div class="flex flex-wrap gap-1.5">
                  <button
                    v-for="v in values"
                    :key="v"
                    class="rounded-full border border-white/10 bg-white/[0.04] px-3 py-1 text-sm text-foreground/90 transition-colors duration-150 hover:border-primary/50 hover:bg-primary/10 hover:text-foreground"
                    :title="t('media.filterByTag', { key, value: v })"
                    @click="filterBy(key, v)"
                  >
                    {{ v }}
                  </button>
                </div>
              </div>
            </div>
            <p v-else class="mt-8 text-sm text-muted-foreground/70">
              {{ t('media.noTags') }}
              <button class="text-primary hover:underline" @click="startEdit">
                {{ t('media.addTags') }}
              </button>
            </p>
          </template>

          <form v-else class="space-y-6" @submit.prevent="save">
            <label class="block space-y-2">
              <span class="text-sm font-medium">{{ t('common.title') }}</span>
              <input
                v-model="editTitle"
                type="text"
                maxlength="500"
                class="h-11 w-full rounded-lg border border-white/10 bg-white/[0.03] px-3 text-lg font-medium outline-none focus:border-primary/50 focus:ring-3 focus:ring-primary/15"
              />
            </label>
            <div class="space-y-2">
              <span class="text-sm font-medium">{{ t('media.tags') }}</span>
              <TagEditor v-model="editTags" :known="catalog.knownTags" />
            </div>
            <div v-if="item.kind === 'video'" class="space-y-2">
              <span class="block text-sm font-medium">{{ t('media.thumbnail') }}</span>
              <Button
                type="button"
                variant="outline"
                size="sm"
                class="border-white/10 bg-white/[0.03]"
                :disabled="!frameVisible || savingThumb"
                data-testid="set-thumb"
                @click="useCurrentFrame"
              >
                <LoaderCircle v-if="savingThumb" class="animate-spin" />
                <ImagePlus v-else />
                {{ t('media.useFrame') }}
              </Button>
              <p class="text-xs text-muted-foreground">
                {{ t('media.useFrameHint') }}
              </p>
            </div>
            <div class="flex gap-2">
              <Button type="submit" :disabled="saving">
                <LoaderCircle v-if="saving" class="animate-spin" />
                {{ t('media.save') }}
              </Button>
              <Button type="button" variant="ghost" @click="editing = false">{{
                t('common.cancel')
              }}</Button>
            </div>
          </form>
        </section>
      </template>
    </div>

    <Transition
      enter-active-class="transition-opacity duration-200"
      enter-from-class="opacity-0"
      leave-active-class="transition-opacity duration-150"
      leave-to-class="opacity-0"
    >
      <div
        v-if="zoomed && item"
        ref="zoomLayer"
        class="fixed inset-0 z-50 flex cursor-zoom-out overflow-auto bg-black"
        role="button"
        :aria-label="t('media.zoomOut')"
        @click="zoomed = false"
      >
        <img :src="contentUrl(item.id)" :alt="displayTitle(item)" class="m-auto max-w-none" />
      </div>
    </Transition>

    <AlertDialog v-model:open="confirmDelete">
      <AlertDialogContent>
        <AlertDialogHeader>
          <AlertDialogTitle>{{ t('media.deleteConfirm') }}</AlertDialogTitle>
          <AlertDialogDescription>
            {{ t('media.deleteConfirmHint', { title: item ? displayTitle(item) : '' }) }}
          </AlertDialogDescription>
        </AlertDialogHeader>
        <AlertDialogFooter>
          <AlertDialogCancel :disabled="deleting">{{ t('common.cancel') }}</AlertDialogCancel>
          <AlertDialogAction
            class="bg-destructive text-white hover:bg-destructive/90"
            :disabled="deleting"
            @click.prevent="remove"
          >
            <LoaderCircle v-if="deleting" class="animate-spin" />
            {{ t('common.delete') }}
          </AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  </div>
</template>
