import { flushPromises, mount } from '@vue/test-utils'
import { NDialogProvider, NMessageProvider } from 'naive-ui'
import { createPinia, setActivePinia, type Pinia } from 'pinia'
import { vi } from 'vitest'
import { defineComponent, h, type Component } from 'vue'
import { createMemoryHistory, createRouter, type Router } from 'vue-router'
import { createAppI18n } from '@/i18n'

export type Handler = (req: Request) => Response | Promise<Response>

export function json(status: number, body?: unknown): Response {
  return new Response(body === undefined ? null : JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  })
}

export function apiError(status: number, code: string, details?: Record<string, unknown>): Response {
  return json(status, { error: { code, message: code, details } })
}

/**
 * 替换全局 fetch。routes 的键是 “方法 路径”，路径不含 /api/v1 前缀，例如 'POST /auth/login'。
 * 返回收到的请求（已 clone，可以读取请求体）。没有登记的接口返回 404。
 */
export function mockApi(routes: Record<string, Handler>): Request[] {
  const calls: Request[] = []
  vi.stubGlobal(
    'fetch',
    vi.fn(async (req: Request) => {
      calls.push(req.clone())
      const key = `${req.method} ${new URL(req.url).pathname.replace(/^\/api\/v1/, '')}`
      const handler = routes[key]
      return handler ? handler(req) : apiError(404, 'not_found')
    }),
  )
  return calls
}

export const systemInfo = (over: Record<string, unknown> = {}) => ({
  name: 'EasyBackup',
  version: '1.0.0',
  apiVersion: 1,
  setupRequired: false,
  ...over,
})

export const adminUser = { id: '27c9fc2a-e48c-4631-854e-22100cf1fba7', username: 'admin' }

// 测试工具里的占位组件不是正式组件，不受“一个文件一个组件”的限制
/* eslint-disable vue/one-component-per-file */
const Dummy = defineComponent({ render: () => h('div') })

export interface Mounted {
  wrapper: ReturnType<typeof mount>
  router: Router
  pinia: Pinia
}

/** 挂载页面，带上 Pinia、i18n、内存路由和消息提示、确认对话框的 Provider。 */
export async function mountView(component: Component, path = '/'): Promise<Mounted> {
  const pinia = createPinia()
  setActivePinia(pinia)
  const names = [
    'overview',
    'plans',
    'runs',
    'repositories',
    'storages',
    'notifications',
    'system',
    'account',
  ]
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/', component: Dummy },
      ...names.map((name) => ({ path: `/${name}`, name, component: Dummy })),
      { path: '/plans/:id', name: 'plan', component: Dummy },
      { path: '/runs/:id', name: 'run', component: Dummy },
      { path: '/repositories/:id', name: 'repository', component: Dummy },
      { path: '/login', name: 'login', component: Dummy },
      { path: '/setup', name: 'setup', component: Dummy },
    ],
  })
  await router.push(path)
  await router.isReady()
  const Root = defineComponent({
    render: () =>
      h(NMessageProvider, null, {
        default: () => h(NDialogProvider, null, { default: () => h(component) }),
      }),
  })
  const wrapper = mount(Root, {
    global: { plugins: [pinia, createAppI18n(), router] },
    attachTo: document.body,
  })
  await flushPromises()
  return { wrapper, router, pinia }
}
