import { API_BASE } from './client'
import type { components } from './schema'

type Run = components['schemas']['Run']

/** 服务端推送的事件（docs/03 §12）。 */
export type ServerEvent =
  | { type: 'run.updated'; data: Run }
  | { type: 'run.progress'; data: Record<string, unknown> & { id: string; done?: boolean } }
  | { type: 'repository.updated'; data: { id: string } }
  | { type: 'alert.updated'; data: unknown }

export const EVENT_TYPES = ['run.updated', 'run.progress', 'repository.updated', 'alert.updated'] as const

export interface EventHandlers {
  onEvent(e: ServerEvent): void
  /** 每次连上（包括重连）时调用。重连后应重新拉取完整状态 */
  onOpen?(): void
  /** 连接断开、浏览器开始自动重连时调用 */
  onClose?(): void
}

/**
 * 实时推送：浏览器自带的 EventSource，接 /api/v1/events（docs/04 §1）。断线后浏览器自己重连，
 * 带的是同一个会话 Cookie，不需要额外鉴权。会话失效时服务端返回 401，EventSource 停止重连，
 * 由下一次普通的接口请求触发回到登录页。
 */
export class EventStream {
  private es?: EventSource

  constructor(private readonly handlers: EventHandlers) {
    this.open()
  }

  private open() {
    const es = new EventSource(`${API_BASE}/events`)
    this.es = es
    es.onopen = () => this.handlers.onOpen?.()
    es.onerror = () => this.handlers.onClose?.()
    for (const type of EVENT_TYPES) {
      es.addEventListener(type, (m) => {
        let data: unknown
        try {
          data = JSON.parse((m as MessageEvent<string>).data)
        } catch {
          return
        }
        this.handlers.onEvent({ type, data } as ServerEvent)
      })
    }
  }

  close() {
    this.es?.close()
    this.es = undefined
  }
}
