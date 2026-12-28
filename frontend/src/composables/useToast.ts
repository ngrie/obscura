import { ref } from 'vue'

export interface Toast {
  id: number
  message: string
  tone: 'info' | 'error' | 'success'
}

const toasts = ref<Toast[]>([])
let nextId = 1

export function useToast() {
  function dismiss(id: number) {
    toasts.value = toasts.value.filter((t) => t.id !== id)
  }
  function show(message: string, tone: Toast['tone'] = 'info', ms = 4500) {
    const id = nextId++
    toasts.value = [...toasts.value, { id, message, tone }]
    setTimeout(() => dismiss(id), ms)
  }
  return {
    toasts,
    dismiss,
    info: (m: string) => show(m, 'info'),
    success: (m: string) => show(m, 'success'),
    error: (m: string) => show(m, 'error', 7000),
  }
}
