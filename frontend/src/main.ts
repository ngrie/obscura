import { createPinia } from 'pinia'
import { createApp } from 'vue'
import App from './App.vue'
import { onUnauthorized } from './api'
import { i18n } from './i18n'
import { router } from './router'
import { endSession } from './session'
import './styles/main.css'

const app = createApp(App)
app.use(createPinia())
app.use(router)
app.use(i18n)
onUnauthorized(() => endSession('expired'))
app.mount('#app')
