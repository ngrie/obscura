<script setup lang="ts">
import { blades, ring } from './logoGeometry'

withDefaults(
  defineProps<{
    size?: number
    wordmark?: boolean
    open?: boolean
  }>(),
  { size: 32, wordmark: false, open: false },
)
</script>

<template>
  <span class="inline-flex items-center gap-3 select-none">
    <svg
      viewBox="0 0 64 64"
      :width="size"
      :height="size"
      fill="currentColor"
      class="logo-mark shrink-0 overflow-visible"
      :class="{ 'is-open': open }"
      aria-hidden="true"
    >
      <path class="logo-ring" fill-rule="evenodd" :d="ring" />
      <path
        v-for="(b, i) in blades"
        :key="i"
        class="logo-blade"
        :d="b.d"
        :style="{ '--dx': b.dx, '--dy': b.dy, '--i': i }"
      />
    </svg>
    <span
      v-if="wordmark"
      class="text-[1.05em] font-light tracking-[0.32em] text-foreground lowercase"
      >obscura</span
    >
    <span v-else class="sr-only">Obscura</span>
  </span>
</template>

<style scoped>
.logo-blade {
  transform-box: view-box;
  transform-origin: 32px 32px;
  transition:
    transform 650ms var(--ease-out-soft),
    opacity 450ms ease-out;
  transition-delay: calc(var(--i) * 25ms);
}

/*
 * Each blade swings around the centre and slides out along its own
 * direction, so the keyhole widens into an open aperture.
 */
.is-open .logo-blade {
  transform: translate(calc(var(--dx) * 9px), calc(var(--dy) * 9px)) rotate(-28deg) scale(0.86);
  opacity: 0;
}

.logo-ring {
  transition: transform 650ms var(--ease-out-soft);
  transform-box: view-box;
  transform-origin: 32px 32px;
}

.is-open .logo-ring {
  transform: scale(1.08);
}

@media (prefers-reduced-motion: reduce) {
  .logo-blade,
  .logo-ring {
    transition: opacity 150ms linear;
    transition-delay: 0ms;
  }
  .is-open .logo-blade {
    transform: none;
  }
  .is-open .logo-ring {
    transform: none;
  }
}
</style>
