import { createRouter, createWebHistory, type RouteLocationRaw, type Router } from 'vue-router'
import { useSessionStore } from '@/stores/session'

declare module 'vue-router' {
  interface RouteMeta {
    /** 不需要登录 */
    public?: boolean
    /** 属于“管理”下的页面，顶栏上“管理”高亮 */
    manage?: boolean
  }
}

const placeholder = () => import('./views/PlaceholderView.vue')

// 页面清单见 docs/04 §2.1。还没有做的页面先用占位页，后续里程碑逐个替换。
export function createAppRouter(): Router {
  const router = createRouter({
    history: createWebHistory(),
    routes: [
      {
        path: '/setup',
        name: 'setup',
        component: () => import('./views/SetupView.vue'),
        meta: { public: true },
      },
      {
        path: '/login',
        name: 'login',
        component: () => import('./views/LoginView.vue'),
        meta: { public: true },
      },
      {
        path: '/',
        component: () => import('./layouts/AppLayout.vue'),
        children: [
          { path: '', redirect: { name: 'overview' } },
          { path: 'overview', name: 'overview', component: () => import('./views/OverviewView.vue') },
          { path: 'plans', name: 'plans', component: () => import('./views/PlansView.vue') },
          { path: 'plans/:id', name: 'plan', component: () => import('./views/PlanDetailView.vue') },
          { path: 'runs', name: 'runs', component: () => import('./views/RunsView.vue') },
          { path: 'runs/:id', name: 'run', component: () => import('./views/RunDetailView.vue') },
          {
            path: 'repositories',
            name: 'repositories',
            component: () => import('./views/RepositoriesView.vue'),
            meta: { manage: true },
          },
          {
            path: 'repositories/:id',
            name: 'repository',
            component: () => import('./views/RepositoryDetailView.vue'),
            meta: { manage: true },
          },
          {
            path: 'storages',
            name: 'storages',
            component: () => import('./views/StoragesView.vue'),
            meta: { manage: true },
          },
          {
            path: 'notifications',
            name: 'notifications',
            component: () => import('./views/NotificationsView.vue'),
            meta: { manage: true },
          },
          { path: 'system', name: 'system', component: placeholder, meta: { manage: true } },
          { path: 'account', name: 'account', component: () => import('./views/AccountView.vue') },
        ],
      },
      { path: '/:pathMatch(.*)*', redirect: '/' },
    ],
  })
  router.beforeEach(guard)
  return router
}

/**
 * 尚未初始化时只能进初始化向导；未登录时去登录页，登录后回到原来要去的页面（docs/04 §2.3）。
 * 服务器连不上时放行，由页面显示错误。
 */
export async function guard(to: {
  name?: unknown
  fullPath: string
  meta: { public?: boolean }
  query: Record<string, unknown>
}): Promise<true | RouteLocationRaw> {
  const session = useSessionStore()
  if (!session.loaded) {
    try {
      await session.load()
    } catch {
      return true
    }
  }
  if (session.info?.setupRequired) return to.name === 'setup' ? true : { name: 'setup' }
  if (to.name === 'setup') return { name: session.user ? 'overview' : 'login' }
  if (to.meta.public) {
    if (to.name === 'login' && session.user) return safeRedirect(to.query.redirect)
    return true
  }
  if (!session.user) return { name: 'login', query: { redirect: to.fullPath } }
  return true
}

/** 只接受站内路径，防止 /login?redirect=https://evil.example 这类开放跳转。 */
export function safeRedirect(target: unknown): RouteLocationRaw {
  if (
    typeof target === 'string' &&
    target.startsWith('/') &&
    !target.startsWith('//') &&
    !target.startsWith('/\\')
  ) {
    return target
  }
  return { name: 'overview' }
}
