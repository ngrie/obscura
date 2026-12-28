import { createRouter, createWebHistory } from 'vue-router'
import { useVaultStore } from '@/stores/vault'

declare module 'vue-router' {
  interface RouteMeta {
    /** 'public' screens are only reachable while locked. */
    access?: 'public' | 'protected'
  }
}

export const router = createRouter({
  history: createWebHistory(),
  routes: [
    {
      path: '/setup',
      name: 'setup',
      component: () => import('@/views/SetupView.vue'),
      meta: { access: 'public' },
    },
    {
      path: '/login',
      name: 'login',
      component: () => import('@/views/LoginView.vue'),
      meta: { access: 'public' },
    },
    {
      path: '/',
      name: 'library',
      component: () => import('@/views/LibraryView.vue'),
      meta: { access: 'protected' },
      children: [
        {
          path: 'media/:id',
          name: 'media',
          component: () => import('@/views/MediaView.vue'),
          meta: { access: 'protected' },
        },
      ],
    },
    { path: '/:pathMatch(.*)*', redirect: '/' },
  ],
})

router.beforeEach(async (to) => {
  const vault = useVaultStore()
  try {
    await vault.ensureStatus()
  } catch {
    // Unreachable server: show the login screen, which reports the error.
    return to.name === 'login' ? true : { name: 'login' }
  }
  if (!vault.initialized) return to.name === 'setup' ? true : { name: 'setup' }
  if (to.name === 'setup') return vault.authenticated ? { name: 'library' } : { name: 'login' }
  if (to.meta.access === 'protected' && !vault.authenticated) {
    const redirect = to.fullPath !== '/' ? to.fullPath : undefined
    return { name: 'login', query: redirect ? { redirect } : {} }
  }
  if (to.name === 'login' && vault.authenticated) return { name: 'library' }
  return true
})
