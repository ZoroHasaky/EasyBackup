import { defineStore } from 'pinia'
import { ref } from 'vue'

// 实时推送（GET /api/v1/events，SSE）的连接状态，顶栏的实例胶囊据此显示圆点（docs/04 §2.2）。
// M1-6 接上 EventSource 之前一直是已连接。
export const useLiveStore = defineStore('live', () => {
  const connected = ref(true)
  return { connected }
})
