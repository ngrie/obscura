<script setup lang="ts">
import { CloudUpload, Plus, SearchX, TriangleAlert, X } from '@lucide/vue'
import { useEventListener } from '@vueuse/core'
import { storeToRefs } from 'pinia'
import { computed, onMounted, ref, useTemplateRef, watch } from 'vue'
import { errorText } from '@/api/errors'
import EmptyState from '@/components/EmptyState.vue'
import FilterChips from '@/components/FilterChips.vue'
import FilterSidebar from '@/components/FilterSidebar.vue'
import MediaCard from '@/components/MediaCard.vue'
import MediaCardSkeleton from '@/components/MediaCardSkeleton.vue'
import MediaRow from '@/components/MediaRow.vue'
import PasswordDialog from '@/components/PasswordDialog.vue'
import SortMenu from '@/components/SortMenu.vue'
import TextDialog from '@/components/TextDialog.vue'
import TopBar from '@/components/TopBar.vue'
import UploadDialog from '@/components/UploadDialog.vue'
import UploadQueue from '@/components/UploadQueue.vue'
import { Button } from '@/components/ui/button'
import { Sheet, SheetContent, SheetHeader, SheetTitle } from '@/components/ui/sheet'
import { useIncrementalList } from '@/composables/useIncrementalList'
import { useToast } from '@/composables/useToast'
import { t } from '@/i18n'
import { readPref, writePref } from '@/lib/uiPrefs'
import { endSession, startLibrarySession } from '@/session'
import { useCatalogStore } from '@/stores/catalog'
import { useJobsStore } from '@/stores/jobs'
import { useVaultStore } from '@/stores/vault'

const catalog = useCatalogStore()
const jobs = useJobsStore()
const vault = useVaultStore()
const toast = useToast()
const { items, results, recent, isFiltering, loaded, loadError, activeTagFilters, kind } =
  storeToRefs(catalog)

const {
  visible: visibleResults,
  hasMore,
  limit,
} = useIncrementalList(results, useTemplateRef<HTMLElement>('sentinel'), [
  () => catalog.query,
  () => catalog.kind,
  () => catalog.tagFilters,
  () => catalog.sortKey,
  () => catalog.sortDir,
])

const sidebarCollapsed = ref(readPref('sidebarCollapsed', false))
const filtersOpen = ref(false)
const uploadOpen = ref(false)
const textOpen = ref(false)
const queueExpanded = ref(true)
const passwordOpen = ref(false)
const locking = ref(false)
const dropActive = ref(false)
const uploadDialog = ref<InstanceType<typeof UploadDialog>>()

const filterCount = computed(() => activeTagFilters.value.length + (kind.value !== 'all' ? 1 : 0))

watch(sidebarCollapsed, (v) => writePref('sidebarCollapsed', v))
watch(
  () => jobs.entries.length,
  (n, old) => {
    if (n > old) queueExpanded.value = true
  },
)

// Successful uploads leave the queue on their own; failures stay visible.
let clearTimer: ReturnType<typeof setTimeout> | undefined
watch(
  () => jobs.busyCount,
  (busy) => {
    clearTimeout(clearTimer)
    if (busy === 0 && jobs.failedCount === 0)
      clearTimer = setTimeout(() => jobs.clearFinished(), 5000)
  },
)

onMounted(startLibrarySession)

function openUpload(files?: Iterable<File>) {
  uploadOpen.value = true
  if (files) uploadDialog.value?.addFiles(files)
}

function openText() {
  uploadOpen.value = false
  textOpen.value = true
}

async function lock() {
  locking.value = true
  try {
    await vault.lock()
    endSession('locked')
  } catch (err) {
    toast.error(t('library.lockFailed', { error: errorText(err) }))
  } finally {
    locking.value = false
  }
}

async function logout() {
  try {
    await vault.logout()
    endSession('logout')
  } catch (err) {
    toast.error(t('library.logoutFailed', { error: errorText(err) }))
  }
}

let dragDepth = 0
const hasFiles = (e: DragEvent) => e.dataTransfer?.types.includes('Files') ?? false
useEventListener(window, 'dragenter', (e: DragEvent) => {
  if (!hasFiles(e) || uploadOpen.value || textOpen.value) return
  dragDepth++
  dropActive.value = true
})
useEventListener(window, 'dragleave', (e: DragEvent) => {
  if (!hasFiles(e) || !dropActive.value) return
  dragDepth = Math.max(0, dragDepth - 1)
  if (dragDepth === 0) dropActive.value = false
})
useEventListener(window, 'dragover', (e: DragEvent) => {
  if (hasFiles(e)) e.preventDefault()
})
useEventListener(window, 'drop', (e: DragEvent) => {
  if (!hasFiles(e)) return
  e.preventDefault()
  const wasActive = dropActive.value
  dragDepth = 0
  dropActive.value = false
  if (wasActive && e.dataTransfer?.files.length) openUpload(e.dataTransfer.files)
})
useEventListener(window, 'beforeunload', (e: BeforeUnloadEvent) => {
  if (jobs.uploadingCount > 0) e.preventDefault()
})
</script>

<template>
  <div class="min-h-dvh">
    <TopBar
      :sidebar-collapsed="sidebarCollapsed"
      :filter-count="filterCount"
      :locking="locking"
      @upload="openUpload()"
      @toggle-queue="queueExpanded = !queueExpanded"
      @toggle-sidebar="sidebarCollapsed = !sidebarCollapsed"
      @open-filters="filtersOpen = true"
      @change-password="passwordOpen = true"
      @logout="logout"
      @lock="lock"
    />

    <div class="flex">
      <aside
        class="sticky top-16 hidden h-[calc(100dvh-4rem)] shrink-0 overflow-hidden border-r border-white/[0.06] transition-[width,opacity] duration-250 ease-(--ease-out-soft) lg:block"
        :class="sidebarCollapsed ? 'w-0 border-r-0 opacity-0' : 'w-64 opacity-100'"
        :aria-hidden="sidebarCollapsed"
        :inert="sidebarCollapsed"
      >
        <div class="h-full w-64 scrollbar-thin overflow-y-auto px-3 py-6">
          <FilterSidebar />
        </div>
      </aside>

      <main class="min-w-0 flex-1 px-4 pt-5 pb-28 sm:px-6 sm:pt-6">
        <div
          v-if="vault.recovered"
          class="mb-6 flex items-start gap-3 rounded-lg border border-primary/25 bg-primary/[0.07] p-4 text-sm"
          role="alert"
        >
          <TriangleAlert class="mt-0.5 size-4 shrink-0 text-primary" />
          <p class="flex-1 leading-relaxed">
            <strong class="font-semibold">{{ t('library.recovered') }}</strong>
            {{ ' ' }}
            <i18n-t keypath="library.recoveredDetail" scope="global">
              <template #catalog
                ><code class="rounded bg-white/5 px-1 text-xs">catalog.enc</code></template
              >
              <template #backup
                ><code class="rounded bg-white/5 px-1 text-xs">catalog.enc.bak</code></template
              >
              <template #orphans
                ><code class="rounded bg-white/5 px-1 text-xs">data/orphans/</code></template
              >
            </i18n-t>
          </p>
          <button
            class="text-muted-foreground transition-colors hover:text-foreground"
            :aria-label="t('library.dismissNotice')"
            @click="vault.dismissRecovered()"
          >
            <X class="size-4" />
          </button>
        </div>

        <div v-if="loadError" class="flex flex-col items-center gap-4 py-24 text-center">
          <p class="text-muted-foreground">
            {{ t('library.loadFailed', { error: errorText(loadError) }) }}
          </p>
          <Button variant="outline" @click="catalog.load()">{{ t('common.retry') }}</Button>
        </div>

        <template v-else-if="!loaded">
          <div class="mb-4 h-5 w-40 animate-pulse rounded bg-white/[0.05]" />
          <div
            class="grid grid-cols-2 gap-3 sm:grid-cols-[repeat(auto-fill,minmax(15rem,1fr))] sm:gap-4"
          >
            <MediaCardSkeleton v-for="n in 12" :key="n" />
          </div>
        </template>

        <EmptyState v-else-if="items.length === 0" @upload="openUpload()" />

        <template v-else>
          <FilterChips class="mb-5" />

          <Transition
            enter-active-class="transition-[opacity,transform] duration-200 ease-out"
            enter-from-class="-translate-y-1 opacity-0"
            leave-active-class="transition-opacity duration-150"
            leave-to-class="opacity-0"
          >
            <MediaRow
              v-if="!isFiltering && items.length > 4"
              :title="t('library.recent')"
              :items="recent"
              class="mb-10"
            />
          </Transition>

          <section>
            <div class="mb-3 flex items-center gap-3">
              <h2 class="text-base font-semibold tracking-tight">
                {{ t(isFiltering ? 'library.results' : 'library.all') }}
              </h2>
              <span class="text-sm text-muted-foreground tabular-nums">{{ results.length }}</span>
              <div class="ml-auto flex items-center gap-2">
                <Button
                  v-if="kind === 'text'"
                  variant="outline"
                  size="sm"
                  data-testid="new-text"
                  @click="openText"
                >
                  <Plus />
                  {{ t('text.new') }}
                </Button>
                <SortMenu />
              </div>
            </div>

            <div
              v-if="results.length"
              class="grid grid-cols-2 gap-3 sm:grid-cols-[repeat(auto-fill,minmax(15rem,1fr))] sm:gap-4 2xl:grid-cols-[repeat(auto-fill,minmax(17rem,1fr))]"
            >
              <MediaCard v-for="item in visibleResults" :key="item.id" :item="item" />
            </div>
            <div v-else class="flex flex-col items-center gap-3 py-20 text-center">
              <SearchX class="size-8 text-muted-foreground/60" />
              <p class="font-medium">{{ t('library.noResults') }}</p>
              <p class="text-sm text-muted-foreground">{{ t('library.noResultsHint') }}</p>
              <Button variant="outline" size="sm" class="mt-2" @click="catalog.clearFilters()">
                {{ t('library.resetFilters') }}
              </Button>
            </div>
            <div v-if="hasMore" :key="limit" ref="sentinel" aria-hidden="true" />
          </section>
        </template>
      </main>
    </div>

    <Sheet v-model:open="filtersOpen">
      <SheetContent side="left" class="w-[85%] max-w-xs gap-0 p-0">
        <SheetHeader class="border-b border-white/[0.06] px-5 py-4">
          <SheetTitle>{{ t('common.filter') }}</SheetTitle>
        </SheetHeader>
        <div class="flex-1 overflow-y-auto px-3 py-5">
          <FilterSidebar />
        </div>
      </SheetContent>
    </Sheet>

    <UploadDialog ref="uploadDialog" v-model:open="uploadOpen" @write-text="openText" />
    <TextDialog v-model:open="textOpen" />
    <PasswordDialog v-model:open="passwordOpen" />
    <UploadQueue v-model:expanded="queueExpanded" />

    <Transition
      enter-active-class="transition-opacity duration-150"
      enter-from-class="opacity-0"
      leave-active-class="transition-opacity duration-150"
      leave-to-class="opacity-0"
    >
      <div
        v-if="dropActive"
        class="pointer-events-none fixed inset-0 z-50 flex items-center justify-center bg-background/80 p-6 backdrop-blur-sm"
      >
        <div
          class="flex size-full flex-col items-center justify-center gap-3 rounded-2xl border-2 border-dashed border-primary/60 bg-primary/[0.04]"
        >
          <CloudUpload class="size-10 text-primary" />
          <p class="text-lg font-medium">{{ t('library.dropHere') }}</p>
        </div>
      </div>
    </Transition>

    <RouterView />
  </div>
</template>
