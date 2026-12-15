import { createPinia } from 'pinia'
import { createApp } from 'vue'
import App from './App.vue'
import { setUnauthorizedHandler } from './api/client'
import { i18n } from './i18n'
import { createAppRouter } from './router'
import { useSessionStore } from './stores/session'
import { initTheme } from './theme/mode'
import './styles/tokens.css'
import './styles/base.css'
import './styles/ui.css'

initTheme()
const pinia = createPinia()
const router = createAppRouter()
createApp(App).use(pinia).use(i18n).use(router).mount('#app')

// 已登录时某个接口返回 401，说明会话过期或在别处被注销，回到登录页并提示“登录已过期”（docs/04 §2.3）。
// 打开页面时用 /me 检查登录状态也会得到 401，那时还没有用户，不处理。
const session = useSessionStore(pinia)
setUnauthorizedHandler(() => {
  if (!session.user) return
  session.expire()
  const current = router.currentRoute.value
  if (!current.meta.public) {
    void router.push({ name: 'login', query: { redirect: current.fullPath, expired: '1' } })
  }
})
