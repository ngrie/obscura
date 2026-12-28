<script setup lang="ts">
import { Check } from '@lucide/vue'
import { computed, ref, watch } from 'vue'
import type { Tags } from '@/api'
import TagEditor from '@/components/TagEditor.vue'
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
import {
  Dialog,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogScrollContent,
  DialogTitle,
} from '@/components/ui/dialog'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Textarea } from '@/components/ui/textarea'
import { t } from '@/i18n'
import { exceededUploadLimit, titleFromText } from '@/lib/files'
import { formatBytes } from '@/lib/format'
import { useCatalogStore } from '@/stores/catalog'
import { useJobsStore } from '@/stores/jobs'
import { useVaultStore } from '@/stores/vault'

const open = defineModel<boolean>('open', { required: true })

const vault = useVaultStore()
const catalog = useCatalogStore()
const jobs = useJobsStore()

const title = ref('')
const text = ref('')
const tags = ref<Tags>({})
const confirmDiscard = ref(false)

const suggestedTitle = computed(() => titleFromText(text.value))
const exceededLimit = computed(() =>
  exceededUploadLimit('text', new Blob([text.value]).size, vault),
)
const valid = computed(() => text.value.trim() !== '' && !exceededLimit.value)
const dirty = computed(
  () => text.value !== '' || title.value.trim() !== '' || Object.keys(tags.value).length > 0,
)

watch(open, (isOpen) => {
  if (isOpen) return
  title.value = ''
  text.value = ''
  tags.value = {}
  confirmDiscard.value = false
})

function requestClose() {
  if (dirty.value) confirmDiscard.value = true
  else open.value = false
}

function submit() {
  if (!valid.value) return
  jobs.enqueue(
    {
      file: new File([text.value], 'text.txt', { type: 'text/plain' }),
      title: title.value.trim() || suggestedTitle.value,
      tags: { ...tags.value },
      downscale: null,
    },
    'text',
  )
  open.value = false
}
</script>

<template>
  <Dialog :open="open" @update:open="(v) => (v ? (open = true) : requestClose())">
    <DialogScrollContent class="gap-5 sm:max-w-2xl">
      <DialogHeader>
        <DialogTitle>{{ t('text.new') }}</DialogTitle>
        <DialogDescription>{{ t('text.hint') }}</DialogDescription>
      </DialogHeader>

      <div class="space-y-2">
        <Label for="text-title">{{ t('common.title') }}</Label>
        <Input
          id="text-title"
          v-model="title"
          maxlength="500"
          autocomplete="off"
          :placeholder="suggestedTitle"
          data-testid="text-title"
        />
      </div>

      <div class="space-y-2">
        <Label for="text-content">{{ t('kind.text') }}</Label>
        <Textarea
          id="text-content"
          v-model="text"
          class="max-h-[50dvh] min-h-48 scrollbar-thin"
          :aria-invalid="exceededLimit > 0"
          :aria-describedby="exceededLimit ? 'text-too-large' : undefined"
          data-testid="text-content"
        />
        <p
          v-if="exceededLimit"
          id="text-too-large"
          class="text-xs text-destructive"
          data-testid="text-too-large"
        >
          {{ t('upload.tooLarge', { max: formatBytes(exceededLimit) }) }}
        </p>
      </div>

      <section class="space-y-2">
        <h3 class="text-sm font-medium">{{ t('media.tags') }}</h3>
        <TagEditor v-model="tags" :known="catalog.knownTags" />
      </section>

      <DialogFooter class="gap-2">
        <Button variant="ghost" data-testid="text-cancel" @click="requestClose">
          {{ t('common.cancel') }}
        </Button>
        <Button :disabled="!valid" data-testid="text-submit" @click="submit">
          <Check />
          {{ t('text.submit') }}
        </Button>
      </DialogFooter>
    </DialogScrollContent>
  </Dialog>

  <AlertDialog v-model:open="confirmDiscard">
    <AlertDialogContent>
      <AlertDialogHeader>
        <AlertDialogTitle>{{ t('text.discardConfirm') }}</AlertDialogTitle>
        <AlertDialogDescription>{{ t('text.discardHint') }}</AlertDialogDescription>
      </AlertDialogHeader>
      <AlertDialogFooter>
        <AlertDialogCancel>{{ t('text.keepEditing') }}</AlertDialogCancel>
        <AlertDialogAction
          class="bg-destructive text-white hover:bg-destructive/90"
          data-testid="text-discard"
          @click="open = false"
        >
          {{ t('text.discard') }}
        </AlertDialogAction>
      </AlertDialogFooter>
    </AlertDialogContent>
  </AlertDialog>
</template>
