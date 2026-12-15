import { createPinia, setActivePinia } from 'pinia'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { adminUser, apiError, json, mockApi, systemInfo } from '@/test/utils'
import { createAppRouter, guard, safeRedirect } from './router'

const to = (name: string, opts: { query?: Record<string, unknown> } = {}) => ({
  name,
  fullPath: `/${name}`,
  meta: { public: name === 'login' || name === 'setup' },
  query: opts.query ?? {},
})

describe('route guard', () => {
  beforeEach(() => setActivePinia(createPinia()))
  afterEach(() => vi.unstubAllGlobals())

  it('sends everything to the setup wizard before setup', async () => {
    mockApi({ 'GET /system/info': () => json(200, systemInfo({ setupRequired: true })) })
    expect(await guard(to('overview'))).toEqual({ name: 'setup' })
    expect(await guard(to('login'))).toEqual({ name: 'setup' })
    expect(await guard(to('setup'))).toBe(true)
  })

  it('requires login and remembers where to go back', async () => {
    mockApi({
      'GET /system/info': () => json(200, systemInfo()),
      'GET /me': () => apiError(401, 'unauthorized'),
    })
    expect(await guard(to('plans'))).toEqual({ name: 'login', query: { redirect: '/plans' } })
    expect(await guard(to('login'))).toBe(true)
    expect(await guard(to('setup'))).toEqual({ name: 'login' })
  })

  it('skips the login page when already logged in', async () => {
    mockApi({
      'GET /system/info': () => json(200, systemInfo()),
      'GET /me': () => json(200, adminUser),
    })
    expect(await guard(to('overview'))).toBe(true)
    expect(await guard(to('login', { query: { redirect: '/runs?kind=backup' } }))).toBe('/runs?kind=backup')
    expect(await guard(to('setup'))).toEqual({ name: 'overview' })
  })

  it('has every page from docs/04 §2.1', () => {
    const paths = createAppRouter()
      .getRoutes()
      .map((r) => r.path)
    for (const p of [
      '/setup',
      '/login',
      '/overview',
      '/plans',
      '/plans/:id',
      '/runs',
      '/runs/:id',
      '/repositories',
      '/repositories/:id',
      '/storages',
      '/notifications',
      '/system',
      '/account',
    ]) {
      expect(paths).toContain(p)
    }
  })

  it('lets the page show the error when the server is unreachable', async () => {
    vi.stubGlobal('fetch', vi.fn().mockRejectedValue(new TypeError('Failed to fetch')))
    expect(await guard(to('overview'))).toBe(true)
  })

  it('only redirects inside the site', () => {
    for (const bad of ['https://evil.example', '//evil.example', '/\\evil.example', 'plans', undefined, 3]) {
      expect(safeRedirect(bad)).toEqual({ name: 'overview' })
    }
    expect(safeRedirect('/plans')).toBe('/plans')
  })
})
