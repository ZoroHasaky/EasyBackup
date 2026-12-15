import { defineStore } from 'pinia'
import { ref } from 'vue'
import { EventStream, type ServerEvent } from '@/api/events'

type Listener = (e: ServerEvent) => void

// 实时推送（GET /api/v1/events，SSE）的连接状态和事件分发。顶栏的实例胶囊据此显示圆点（docs/04 §2.2），
// 页面用 on() 订阅自己关心的事件。重连后通知订阅者重新拉取完整状态（onReconnect）。
export const useLiveStore = defineStore('live', () => {
  const connected = ref(false)
  let stream: EventStream | undefined
  let everOpened = false
  const listeners = new Set<Listener>()
  const reconnectListeners = new Set<() => void>()

  function connect() {
    if (stream || typeof EventSource === 'undefined') return
    watchVisibility()
    open()
  }

  function open() {
    stream = new EventStream({
      onOpen: () => {
        connected.value = true
        if (everOpened) reconnectListeners.forEach((f) => f())
        everOpened = true
      },
      onClose: () => (connected.value = false),
      onEvent: (e) => listeners.forEach((f) => f(e)),
    })
  }

  function disconnect() {
    stream?.close()
    stream = undefined
    connected.value = false
    everOpened = false
    removeEventListener?.()
    removeEventListener = undefined
  }

  // 浏览器对同一个地址最多同时开 6 个 HTTP/1.1 连接。每个推送连接一直占着一个：开了几个标签页，
  // 或者离开的页面留在往返缓存里时，普通的接口请求会排队等很久。页面不可见或离开时断开推送，
  // 回来时重新连接，并通知页面重新拉取（错过的事件不补发）。
  let removeEventListener: (() => void) | undefined
  function watchVisibility() {
    if (removeEventListener || typeof document === 'undefined') return
    const pause = () => {
      if (!stream) return
      stream.close()
      stream = undefined
      connected.value = false
    }
    const resume = () => {
      if (stream || document.visibilityState !== 'visible') return
      open()
    }
    const onVisibility = () => (document.visibilityState === 'hidden' ? pause() : resume())
    document.addEventListener('visibilitychange', onVisibility)
    window.addEventListener('pagehide', pause)
    window.addEventListener('pageshow', resume)
    removeEventListener = () => {
      document.removeEventListener('visibilitychange', onVisibility)
      window.removeEventListener('pagehide', pause)
      window.removeEventListener('pageshow', resume)
    }
  }

  /** 订阅事件，返回退订函数。页面在 onBeforeUnmount 里退订。 */
  function on(f: Listener): () => void {
    listeners.add(f)
    return () => listeners.delete(f)
  }

  function onReconnect(f: () => void): () => void {
    reconnectListeners.add(f)
    return () => reconnectListeners.delete(f)
  }

  /** 测试用：直接分发一个事件 */
  function emit(e: ServerEvent) {
    listeners.forEach((f) => f(e))
  }

  return { connected, connect, disconnect, on, onReconnect, emit }
})
