import { defineStore } from 'pinia'
import { computed, ref } from 'vue'
import { api } from '@/api/client'
import type { components } from '@/api/schema'
import { useLiveStore } from './live'

type Alert = components['schemas']['Alert']

// 需要处理的提示（GET /overview 的 alerts）。顶栏“管理”上的黄色圆点只看仓库的提示：
// 校验失败、还没有下载恢复凭据（docs/04 §2.2）。提示或仓库有变化时重新拉取。
export const useAlertsStore = defineStore('alerts', () => {
  const alerts = ref<Alert[]>([])
  let off: (() => void) | undefined
  let timer: ReturnType<typeof setTimeout> | undefined

  // 只是一个提示圆点：请求失败时保持原样，不打扰页面
  async function load() {
    try {
      const { data } = await api.GET('/overview')
      if (data) alerts.value = data.alerts
    } catch {
      /* 连不上服务器时由页面显示错误 */
    }
  }
  function reload() {
    if (timer) return
    timer = setTimeout(() => {
      timer = undefined
      void load()
    }, 500)
  }

  function start() {
    if (off) return
    void load()
    const live = useLiveStore()
    const offEvents = live.on((e) => {
      if (e.type === 'alert.updated' || e.type === 'repository.updated') reload()
    })
    const offReconnect = live.onReconnect(reload)
    off = () => {
      offEvents()
      offReconnect()
    }
  }
  function stop() {
    off?.()
    off = undefined
    if (timer) clearTimeout(timer)
    timer = undefined
  }

  const manage = computed(() =>
    alerts.value.some((a) => a.kind === 'check_failed' || a.kind === 'kit_missing'),
  )
  return { alerts, manage, start, stop, load }
})
