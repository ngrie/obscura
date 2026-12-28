<script setup lang="ts">
import {
  KeyRound,
  Languages,
  LoaderCircle,
  LockKeyhole,
  LogOut,
  PanelLeftClose,
  PanelLeftOpen,
  Search,
  Settings,
  SlidersHorizontal,
  Upload,
  X,
} from '@lucide/vue'
import { useEventListener } from '@vueuse/core'
import { storeToRefs } from 'pinia'
import { computed, ref } from 'vue'
import Logo from '@/components/Logo.vue'
import { Button } from '@/components/ui/button'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuSeparator,
  DropdownMenuSub,
  DropdownMenuSubContent,
  DropdownMenuSubTrigger,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu'
import { Tooltip, TooltipContent, TooltipTrigger } from '@/components/ui/tooltip'
import { locale, localeNames, setLocale, t, type Locale } from '@/i18n'
import { useCatalogStore } from '@/stores/catalog'
import { useJobsStore } from '@/stores/jobs'

defineProps<{ sidebarCollapsed: boolean; filterCount: number; locking: boolean }>()
const emit = defineEmits<{
  upload: []
  toggleQueue: []
  toggleSidebar: []
  openFilters: []
  changePassword: []
  logout: []
  lock: []
}>()

const catalog = useCatalogStore()
const jobs = useJobsStore()
const { query } = storeToRefs(catalog)
const search = ref<HTMLInputElement>()

const busy = computed(() => jobs.busyCount)
const language = computed({
  get: () => locale.value,
  set: (v: string) => setLocale(v as Locale),
})

function isEditable(el: EventTarget | null) {
  return (
    el instanceof HTMLElement &&
    (el.isContentEditable || ['INPUT', 'TEXTAREA', 'SELECT'].includes(el.tagName))
  )
}

useEventListener(window, 'keydown', (e: KeyboardEvent) => {
  if (e.key !== '/' || e.ctrlKey || e.metaKey || e.altKey || isEditable(e.target)) return
  if (document.querySelector('[role="dialog"]')) return
  e.preventDefault()
  search.value?.focus()
  search.value?.select()
})

function onSearchKey(e: KeyboardEvent) {
  if (e.key === 'Escape') {
    if (query.value) query.value = ''
    else search.value?.blur()
  }
}
</script>

<template>
  <header
    class="sticky top-0 z-30 border-b border-white/[0.06] bg-background/80 backdrop-blur-xl supports-[backdrop-filter]:bg-background/65"
  >
    <div class="flex h-16 items-center gap-2 px-4 sm:gap-3 sm:px-6">
      <Tooltip>
        <TooltipTrigger as-child>
          <Button
            variant="ghost"
            size="icon"
            class="hidden text-muted-foreground lg:inline-flex"
            :aria-label="t(sidebarCollapsed ? 'topBar.showFilters' : 'topBar.hideFilters')"
            @click="emit('toggleSidebar')"
          >
            <PanelLeftOpen v-if="sidebarCollapsed" />
            <PanelLeftClose v-else />
          </Button>
        </TooltipTrigger>
        <TooltipContent>{{
          t(sidebarCollapsed ? 'topBar.showFilters' : 'topBar.hideFilters')
        }}</TooltipContent>
      </Tooltip>

      <RouterLink
        to="/"
        class="mr-1 flex items-center rounded-md text-primary outline-none focus-visible:ring-3 focus-visible:ring-ring sm:mr-3"
        :aria-label="t('topBar.home')"
        @click="catalog.clearFilters()"
      >
        <Logo :size="28" />
        <span
          class="ml-3 hidden text-[15px] font-light tracking-[0.32em] text-foreground lowercase md:inline"
          >obscura</span
        >
      </RouterLink>

      <div class="relative min-w-0 flex-1 md:max-w-md">
        <Search
          class="pointer-events-none absolute top-1/2 left-3 size-4 -translate-y-1/2 text-muted-foreground"
        />
        <input
          ref="search"
          v-model="query"
          type="search"
          :placeholder="t('topBar.search')"
          :aria-label="t('topBar.searchTitles')"
          autocomplete="off"
          spellcheck="false"
          class="h-9 w-full rounded-full border border-white/[0.07] bg-white/[0.04] pr-9 pl-9 text-sm transition-[border-color,background-color,box-shadow] duration-150 outline-none placeholder:text-muted-foreground/80 hover:bg-white/[0.06] focus:border-primary/50 focus:bg-white/[0.06] focus:ring-3 focus:ring-primary/15 [&::-webkit-search-cancel-button]:hidden"
          @keydown="onSearchKey"
        />
        <button
          v-if="query"
          class="absolute top-1/2 right-2 flex size-6 -translate-y-1/2 items-center justify-center rounded-full text-muted-foreground hover:text-foreground"
          :aria-label="t('topBar.clearSearch')"
          @click="query = ''"
        >
          <X class="size-3.5" />
        </button>
        <kbd
          v-else
          class="pointer-events-none absolute top-1/2 right-3 hidden -translate-y-1/2 rounded border border-white/10 px-1.5 font-sans text-[10px] text-muted-foreground sm:block"
          >/</kbd
        >
      </div>

      <Button
        variant="ghost"
        size="icon"
        class="relative text-muted-foreground lg:hidden"
        :aria-label="t('common.filter')"
        @click="emit('openFilters')"
      >
        <SlidersHorizontal />
        <span
          v-if="filterCount > 0"
          class="absolute top-1 right-1 flex size-4 items-center justify-center rounded-full bg-primary text-[10px] font-semibold text-primary-foreground"
          >{{ filterCount }}</span
        >
      </Button>

      <div class="ml-auto flex items-center gap-1.5 sm:gap-2">
        <Tooltip v-if="busy > 0">
          <TooltipTrigger as-child>
            <Button
              variant="ghost"
              size="sm"
              class="gap-1.5 text-primary"
              :aria-label="t('queue.running', busy)"
              @click="emit('toggleQueue')"
            >
              <LoaderCircle class="animate-spin" />
              <span class="tabular-nums">{{ busy }}</span>
            </Button>
          </TooltipTrigger>
          <TooltipContent>{{ t('topBar.uploads') }}</TooltipContent>
        </Tooltip>

        <Button class="hidden sm:inline-flex" @click="emit('upload')">
          <Upload />
          {{ t('topBar.upload') }}
        </Button>
        <Button
          size="icon"
          class="sm:hidden"
          :aria-label="t('topBar.upload')"
          @click="emit('upload')"
        >
          <Upload />
        </Button>

        <DropdownMenu>
          <DropdownMenuTrigger as-child>
            <Button
              variant="ghost"
              size="icon"
              class="text-muted-foreground"
              :aria-label="t('topBar.settings')"
            >
              <Settings />
            </Button>
          </DropdownMenuTrigger>
          <DropdownMenuContent align="end" class="w-52">
            <DropdownMenuItem @select="emit('changePassword')">
              <KeyRound />
              {{ t('password.change') }}
            </DropdownMenuItem>
            <DropdownMenuSub>
              <DropdownMenuSubTrigger>
                <Languages />
                {{ t('topBar.language') }}
              </DropdownMenuSubTrigger>
              <DropdownMenuSubContent>
                <DropdownMenuRadioGroup v-model="language">
                  <DropdownMenuRadioItem
                    v-for="(name, l) in localeNames"
                    :key="l"
                    :value="l"
                    :lang="l"
                  >
                    {{ name }}
                  </DropdownMenuRadioItem>
                </DropdownMenuRadioGroup>
              </DropdownMenuSubContent>
            </DropdownMenuSub>
            <DropdownMenuSeparator />
            <DropdownMenuItem @select="emit('logout')">
              <LogOut />
              {{ t('topBar.logout') }}
            </DropdownMenuItem>
          </DropdownMenuContent>
        </DropdownMenu>

        <Tooltip>
          <TooltipTrigger as-child>
            <Button
              variant="outline"
              class="border-white/10 bg-white/[0.03] max-sm:size-9 max-sm:px-0"
              :disabled="locking"
              :aria-label="t('topBar.lockVault')"
              @click="emit('lock')"
            >
              <LoaderCircle v-if="locking" class="animate-spin" />
              <LockKeyhole v-else />
              <span class="hidden sm:inline">{{ t('topBar.lock') }}</span>
            </Button>
          </TooltipTrigger>
          <TooltipContent>{{ t('topBar.lockHint') }}</TooltipContent>
        </Tooltip>
      </div>
    </div>
  </header>
</template>
