import { flushPromises } from '@vue/test-utils'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { useSessionStore } from '@/stores/session'
import { adminUser, apiError, mockApi, mountView, systemInfo } from '@/test/utils'
import AccountView from './AccountView.vue'

async function mountAccount(routes: Parameters<typeof mockApi>[0] = {}) {
  const calls = mockApi(routes)
  const m = await mountView(AccountView, '/account')
  const session = useSessionStore(m.pinia)
  session.info = systemInfo() as never
  session.user = adminUser as never
  await flushPromises()
  return { ...m, calls }
}

async function fillPassword(w: Awaited<ReturnType<typeof mountAccount>>['wrapper'], current: string) {
  await w.get('[data-test="pw-current"] input').setValue(current)
  await w.get('[data-test="pw-new"] input').setValue('new-garden-path-7')
  await w.get('[data-test="pw-confirm"] input').setValue('new-garden-path-7')
  await w.get('[data-test="pw-save"]').trigger('click')
  await flushPromises()
}

describe('AccountView', () => {
  afterEach(() => {
    vi.unstubAllGlobals()
    localStorage.clear()
    document.body.innerHTML = ''
  })

  it('switches the appearance', async () => {
    const { wrapper } = await mountAccount()
    await wrapper.get('[data-test="theme-dark"]').trigger('click')
    expect(document.documentElement.dataset.theme).toBe('dark')
    expect(localStorage.getItem('easybackup.theme')).toBe('dark')
    await wrapper.get('[data-test="theme-system"]').trigger('click')
    expect(localStorage.getItem('easybackup.theme')).toBeNull()
  })

  it('changes the password', async () => {
    const { wrapper, calls } = await mountAccount({
      'PUT /me/password': () => new Response(null, { status: 204 }),
    })
    await fillPassword(wrapper, 'kitchen-window-42')
    expect(await calls[0]?.json()).toEqual({
      currentPassword: 'kitchen-window-42',
      newPassword: 'new-garden-path-7',
    })
    expect(wrapper.find('[data-test="pw-error"]').exists()).toBe(false)
  })

  it('shows why the password was not changed', async () => {
    const { wrapper } = await mountAccount({ 'PUT /me/password': () => apiError(400, 'wrong_password') })
    await fillPassword(wrapper, 'wrong-pass-1')
    expect(wrapper.get('[data-test="pw-error"]').text()).toBe('当前密码不对')
  })

  it('logs out with a JSON content type and goes to the login page', async () => {
    const { wrapper, router, calls } = await mountAccount({
      'POST /auth/logout': () => new Response(null, { status: 204 }),
    })
    await wrapper.get('[data-test="logout"]').trigger('click')
    await flushPromises()
    expect(calls[0]?.headers.get('Content-Type')).toBe('application/json')
    expect(router.currentRoute.value.name).toBe('login')
  })
})
