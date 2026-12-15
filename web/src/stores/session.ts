import { defineStore } from 'pinia'
import { ref } from 'vue'
import { api, toApiError } from '@/api/client'
import type { components } from '@/api/schema'

type SystemInfo = components['schemas']['SystemInfo']
type User = components['schemas']['User']
type SetupInput = components['schemas']['SetupInput']

// 实例信息与当前登录的用户。页面加载时由路由守卫调用 load()。
// 接口出错时抛出 ApiError（见 toApiError），由页面按错误码显示文案。
export const useSessionStore = defineStore('session', () => {
  const info = ref<SystemInfo>()
  const user = ref<User>()
  const loaded = ref(false)

  async function loadInfo() {
    const { data, error } = await api.GET('/system/info')
    if (error || !data) throw toApiError(error)
    info.value = data
  }

  /** 读取实例信息和登录状态（docs/04 §2.3）。 */
  async function load() {
    await loadInfo()
    user.value = undefined
    if (!info.value?.setupRequired) {
      const { data, error, response } = await api.GET('/me')
      if (data) user.value = data
      else if (response.status !== 401) throw toApiError(error)
    }
    loaded.value = true
  }

  async function login(username: string, password: string, rememberMe: boolean) {
    const { data, error } = await api.POST('/auth/login', { body: { username, password, rememberMe } })
    if (error || !data) throw toApiError(error)
    user.value = data
  }

  async function logout() {
    // 会话已经失效时服务端返回 401，本地照样清除
    await api.POST('/auth/logout')
    user.value = undefined
  }

  /** 完成初始化。服务端同时写入会话 Cookie，完成后已经是登录状态。 */
  async function setup(req: SetupInput) {
    const { data, error } = await api.POST('/setup', { body: req })
    if (error || !data) throw toApiError(error)
    user.value = data
    await loadInfo()
  }

  /** 会话在别处失效时调用。 */
  function expire() {
    user.value = undefined
  }

  return { info, user, loaded, load, loadInfo, login, logout, setup, expire }
})
