import { flushPromises } from '@vue/test-utils'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { adminUser, apiError, json, mockApi, mountView } from '@/test/utils'
import LoginView from './LoginView.vue'

async function fillAndSubmit(
  w: Awaited<ReturnType<typeof mountView>>['wrapper'],
  password = 'kitchen-window-42',
) {
  await w.get('[data-test="username"] input').setValue('Admin')
  await w.get('[data-test="password"] input').setValue(password)
  await w.get('[data-test="submit"]').trigger('click')
  await flushPromises()
}

describe('LoginView', () => {
  afterEach(() => {
    vi.unstubAllGlobals()
    document.body.innerHTML = ''
  })

  it('logs in and goes back to the requested page', async () => {
    const calls = mockApi({ 'POST /auth/login': () => json(200, adminUser) })
    const { wrapper, router } = await mountView(LoginView, '/login?redirect=/runs%3Fkind%3Dbackup')
    await fillAndSubmit(wrapper)
    expect(await calls[0]?.json()).toEqual({
      username: 'Admin',
      password: 'kitchen-window-42',
      rememberMe: false,
    })
    expect(router.currentRoute.value.fullPath).toBe('/runs?kind=backup')
  })

  it('shows a localized message for a wrong password and clears it', async () => {
    mockApi({ 'POST /auth/login': () => apiError(401, 'invalid_credentials') })
    const { wrapper, router } = await mountView(LoginView, '/login')
    await fillAndSubmit(wrapper, 'wrong-password')
    expect(wrapper.get('[data-test="error"]').text()).toBe('用户名或密码错误')
    expect((wrapper.get('[data-test="password"] input').element as HTMLInputElement).value).toBe('')
    expect(router.currentRoute.value.name).toBe('login')
  })

  it('tells how long to wait when rate limited', async () => {
    mockApi({ 'POST /auth/login': () => apiError(429, 'rate_limited', { retryAfterSeconds: 850 }) })
    const { wrapper } = await mountView(LoginView, '/login')
    await fillAndSubmit(wrapper)
    expect(wrapper.get('[data-test="error"]').text()).toContain('15 分钟后再试')
  })

  it('explains an expired session', async () => {
    mockApi({})
    const { wrapper } = await mountView(LoginView, '/login?expired=1')
    expect(wrapper.text()).toContain('登录已过期')
  })
})

it('shows the reset-password command', async () => {
  mockApi({})
  const { wrapper } = await mountView(LoginView, '/login')
  await wrapper.get('.eb-link').trigger('click')
  expect(wrapper.text()).toContain('docker exec -it easybackup easybackup reset-password')
  vi.unstubAllGlobals()
  document.body.innerHTML = ''
})
