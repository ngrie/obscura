<script setup lang="ts">
import { ChevronDown, CircleAlert, CircleCheck, LoaderCircle, RotateCcw, X } from '@lucide/vue'
import { computed } from 'vue'
import KindIcon from '@/components/KindIcon.vue'
import { t } from '@/i18n'
import { useJobsStore, type QueueEntry } from '@/stores/jobs'

const expanded = defineModel<boolean>('expanded', { default: true })
const jobs = useJobsStore()

const summary = computed(() => {
  const busy = jobs.busyCount
  if (busy > 0) return t('queue.running', busy)
  if (jobs.failedCount > 0) return t('queue.errors', jobs.failedCount)
  return t('queue.allDone')
})

const overall = computed(() => {
  const list = jobs.entries.filter((e) => e.state !== 'canceled')
  if (list.length === 0) return 0
  const sum = list.reduce(
    (acc, e) => acc + (e.state === 'uploading' || e.state === 'pending' ? e.progress : 1),
    0,
  )
  return sum / list.length
})

function statusText(e: QueueEntry) {
  switch (e.state) {
    case 'pending':
      return t('queue.pending')
    case 'uploading':
      return t('queue.uploading', { percent: Math.floor(e.progress * 100) })
    case 'queued':
      return t('queue.queued')
    case 'processing':
      return t('queue.processing')
    case 'done':
      return t('queue.done')
    case 'failed':
      return e.error ?? t('jobErrors.failed')
    case 'canceled':
      return e.error ?? t('jobErrors.canceled')
  }
}

const finished = (e: QueueEntry) => ['done', 'failed', 'canceled'].includes(e.state)
const canRetry = (e: QueueEntry) =>
  e.localId !== undefined &&
  jobs.uploads.some((u) => u.id === e.localId && u.phase === 'failed' && u.params.file.size > 0)
</script>

<template>
  <Transition
    enter-active-class="transition duration-200 ease-out"
    enter-from-class="translate-y-3 opacity-0"
    leave-active-class="transition duration-150 ease-in"
    leave-to-class="translate-y-3 opacity-0"
  >
    <aside
      v-if="jobs.entries.length"
      class="fixed right-3 bottom-3 left-3 z-40 overflow-hidden rounded-xl border bg-popover/95 shadow-2xl shadow-black/50 backdrop-blur-xl sm:right-5 sm:bottom-5 sm:left-auto sm:w-[22rem]"
      :aria-label="t('queue.label')"
      data-testid="upload-queue"
    >
      <header class="flex items-center gap-2 py-2.5 pr-2 pl-4">
        <LoaderCircle v-if="jobs.busyCount > 0" class="size-4 animate-spin text-primary" />
        <CircleAlert v-else-if="jobs.failedCount > 0" class="size-4 text-destructive" />
        <CircleCheck v-else class="size-4 text-primary" />
        <span class="flex-1 text-sm font-medium">{{ summary }}</span>
        <button
          v-if="jobs.entries.some(finished)"
          class="rounded-md px-2 py-1 text-xs text-muted-foreground transition-colors hover:bg-white/5 hover:text-foreground"
          @click="jobs.clearFinished()"
        >
          {{ t('queue.clear') }}
        </button>
        <button
          class="flex size-7 items-center justify-center rounded-md text-muted-foreground transition-colors hover:bg-white/5 hover:text-foreground"
          :aria-label="t(expanded ? 'queue.collapse' : 'queue.expand')"
          :aria-expanded="expanded"
          @click="expanded = !expanded"
        >
          <ChevronDown
            class="size-4 transition-transform duration-200"
            :class="expanded ? '' : 'rotate-180'"
          />
        </button>
      </header>
      <div v-if="!expanded && jobs.busyCount > 0" class="h-0.5 bg-white/5">
        <div
          class="h-full bg-primary transition-[width] duration-300"
          :style="{ width: `${overall * 100}%` }"
        />
      </div>
      <ul
        v-if="expanded"
        class="max-h-72 scrollbar-thin overflow-y-auto border-t border-white/[0.06] py-1"
      >
        <li
          v-for="e in jobs.entries"
          :key="e.key"
          class="group/entry flex items-center gap-3 px-4 py-2.5"
        >
          <span
            class="flex size-8 shrink-0 items-center justify-center rounded-md bg-white/5 text-muted-foreground"
          >
            <KindIcon :kind="e.kind" class="size-4" />
          </span>
          <div class="min-w-0 flex-1">
            <RouterLink
              v-if="e.state === 'done' && e.itemId"
              :to="{ name: 'media', params: { id: e.itemId } }"
              class="block truncate text-sm hover:text-primary"
              >{{ e.label }}</RouterLink
            >
            <p v-else class="truncate text-sm">{{ e.label }}</p>
            <p
              class="truncate text-xs tabular-nums"
              :class="
                e.state === 'failed'
                  ? 'text-destructive'
                  : e.state === 'done'
                    ? 'text-primary'
                    : 'text-muted-foreground'
              "
            >
              {{ statusText(e) }}
            </p>
            <div
              v-if="e.state === 'uploading' || e.state === 'processing' || e.state === 'queued'"
              class="mt-1.5 h-1 overflow-hidden rounded-full bg-white/[0.07]"
            >
              <div
                v-if="e.state === 'uploading'"
                class="h-full rounded-full bg-primary transition-[width] duration-300"
                :style="{ width: `${e.progress * 100}%` }"
              />
              <div
                v-else-if="e.state === 'processing'"
                class="indeterminate h-full w-1/3 rounded-full bg-primary/80"
              />
            </div>
          </div>
          <button
            v-if="canRetry(e)"
            class="flex size-7 items-center justify-center rounded-md text-muted-foreground transition-colors hover:bg-white/5 hover:text-foreground"
            :aria-label="t('common.retry')"
            @click="jobs.retry(e.localId!)"
          >
            <RotateCcw class="size-3.5" />
          </button>
          <button
            v-if="e.localId && (e.state === 'pending' || e.state === 'uploading')"
            class="flex size-7 items-center justify-center rounded-md text-muted-foreground transition-colors hover:bg-white/5 hover:text-foreground"
            :aria-label="t('queue.cancelUpload')"
            @click="jobs.cancel(e.localId)"
          >
            <X class="size-4" />
          </button>
          <button
            v-else-if="finished(e)"
            class="flex size-7 items-center justify-center rounded-md text-muted-foreground opacity-60 transition hover:bg-white/5 hover:text-foreground hover:opacity-100"
            :aria-label="t('queue.dismiss')"
            @click="jobs.dismiss(e.key)"
          >
            <X class="size-4" />
          </button>
        </li>
      </ul>
    </aside>
  </Transition>
</template>

<style scoped>
.indeterminate {
  animation: indeterminate 1.3s ease-in-out infinite;
}

@keyframes indeterminate {
  from {
    transform: translateX(-100%);
  }
  to {
    transform: translateX(300%);
  }
}
</style>
