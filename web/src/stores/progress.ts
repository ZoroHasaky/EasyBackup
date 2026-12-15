import { defineStore } from 'pinia'
import { ref } from 'vue'
import { useLiveStore } from './live'

/** 一次备份的进度（restic 的 status，经服务端转发，docs/03 §12 run.progress）。 */
export interface RunProgress {
  id: string
  kind?: string
  planId?: string
  repositoryId?: string
  percent?: number
  filesDone?: number
  totalFiles?: number
  bytesDone?: number
  totalBytes?: number
  secondsRemaining?: number
  currentFiles?: string[]
  done?: boolean
}

// 各个运行中的操作的最新进度，按运行 ID 索引。页面直接读，不用各自订阅 run.progress。
export const useProgressStore = defineStore('progress', () => {
  const byRun = ref<Record<string, RunProgress>>({})
  let off: (() => void) | undefined

  function drop(id: string) {
    if (!(id in byRun.value)) return
    const next = { ...byRun.value }
    delete next[id]
    byRun.value = next
  }

  function start() {
    if (off) return
    off = useLiveStore().on((e) => {
      if (e.type === 'run.progress') {
        const p = e.data as unknown as RunProgress
        if (p.done) drop(p.id)
        else {
          byRun.value = { ...byRun.value, [p.id]: { ...byRun.value[p.id], ...p } }
        }
      } else if (e.type === 'run.updated' && !['queued', 'running'].includes(e.data.status)) {
        drop(e.data.id)
      }
    })
  }

  return { byRun, start }
})
