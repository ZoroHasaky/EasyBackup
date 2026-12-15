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
