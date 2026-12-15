import { flushPromises, type VueWrapper } from '@vue/test-utils'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { adminUser, apiError, json, mockApi, mountView, systemInfo, type Handler } from '@/test/utils'
import SetupView from './SetupView.vue'

const status = (over: Record<string, unknown> = {}) =>
  json(200, {
    setupRequired: true,
    codeLocked: false,
    timezone: 'Asia/Shanghai',
    sourceRoot: '/sources',
    sources: [
      { name: 'photos', readOnly: true },
      { name: 'docs', readOnly: false },
    ],
    restoreRoot: '/restore',
    restoreWritable: true,
    ...over,
  })

function routes(over: Record<string, Handler> = {}): Record<string, Handler> {
  return {
    'GET /setup/status': () => status(),
    'POST /setup/verify-code': () => new Response(null, { status: 204 }),
    'POST /setup': () => json(200, adminUser),
    'GET /system/info': () => json(200, systemInfo()),
    ...over,
  }
}

async function click(w: VueWrapper, selector: string) {
  // 三个步骤的表单都在页面上（v-show），只点当前可见的那个
  const el = w
    .findAll(selector)
    .find((b) => (b.element as HTMLElement).closest('form')?.style.display !== 'none')
  if (!el) throw new Error(`no visible ${selector}`)
  await el.trigger('click')
  await flushPromises()
}

async function fillAll(w: VueWrapper, code = 'abcd-2345') {
  await w.get('[data-test="code"] input').setValue(code)
  await click(w, '[data-test="next"]')
  await w.get('[data-test="username"] input').setValue(' Admin ')
  await w.get('[data-test="password"] input').setValue('kitchen-window-42')
  await w.get('[data-test="confirm"] input').setValue('kitchen-window-42')
  await click(w, '[data-test="next"]')
  await w.get('[data-test="instance-name"] input').setValue('家里的 NAS')
}

const errorText = (w: VueWrapper) => w.find('[data-test="error"]').text()
const visible = (w: VueWrapper, selector: string) =>
  (w.get(selector).element as HTMLElement).closest('form')?.style.display !== 'none'

describe('SetupView', () => {
  afterEach(() => {
    vi.unstubAllGlobals()
    document.body.innerHTML = ''
  })

  it('creates the admin and opens the overview', async () => {
    const calls = mockApi(routes())
    const { wrapper, router } = await mountView(SetupView, '/setup')
    await fillAll(wrapper)
    expect(wrapper.get('[data-test="timezone"]').text()).toBe('Asia/Shanghai')
    expect(wrapper.get('[data-test="sources"]').text()).toContain('/sources/photos')
    expect(wrapper.get('[data-test="sources"]').text()).toContain('只读')
    expect(wrapper.find('[data-test="no-sources"]').exists()).toBe(false)
    expect(wrapper.get('[data-test="restore"]').text()).toBe('/restore 可写')
    await click(wrapper, '[data-test="submit"]')

    const verify = calls.find((r) => r.url.endsWith('/setup/verify-code'))
    expect(await verify?.json()).toEqual({ setupCode: 'ABCD2345' })
    const setup = calls.find((r) => r.url.endsWith('/setup') && r.method === 'POST')
    expect(setup?.headers.get('Content-Type')).toBe('application/json')
    expect(await setup?.json()).toEqual({
      setupCode: 'ABCD2345',
      username: 'admin',
      password: 'kitchen-window-42',
      instanceName: '家里的 NAS',
    })
    // 服务端直接登录，不再单独调用登录接口
    expect(calls.some((r) => r.url.endsWith('/auth/login'))).toBe(false)
    expect(router.currentRoute.value.name).toBe('overview')
  })

  it('validates each step before moving on', async () => {
    mockApi(routes())
    const { wrapper } = await mountView(SetupView, '/setup')
    await wrapper.get('[data-test="code"] input').setValue('abc')
    await click(wrapper, '[data-test="next"]')
    expect(errorText(wrapper)).toBe('请输入 8 位初始化码')

    await wrapper.get('[data-test="code"] input').setValue('ABCD2345')
    await click(wrapper, '[data-test="next"]')
    await wrapper.get('[data-test="username"] input').setValue('admin')
    await wrapper.get('[data-test="password"] input').setValue('kitchen-window-42')
    await wrapper.get('[data-test="confirm"] input').setValue('kitchen-window-43')
    await click(wrapper, '[data-test="next"]')
    expect(errorText(wrapper)).toBe('两次输入的密码不一致')
  })

  it('checks the setup code on the server at step one', async () => {
    mockApi(
      routes({
        'POST /setup/verify-code': () => apiError(400, 'setup_code_invalid', { remainingAttempts: 7 }),
      }),
    )
    const { wrapper } = await mountView(SetupView, '/setup')
    await wrapper.get('[data-test="code"] input').setValue('ZZZZ-ZZZZ')
    await click(wrapper, '[data-test="next"]')
    expect(errorText(wrapper)).toBe('初始化码不正确，还可以再试 7 次')
    expect(visible(wrapper, '[data-test="username"]')).toBe(false)
  })

  it('goes back to the step the server complained about', async () => {
    mockApi(routes({ 'POST /setup': () => apiError(400, 'weak_password', { reason: 'common' }) }))
    const { wrapper } = await mountView(SetupView, '/setup')
    await fillAll(wrapper)
    await click(wrapper, '[data-test="submit"]')
    expect(errorText(wrapper)).toBe('这个密码太常见，容易被猜中，请换一个')
    expect(visible(wrapper, '[data-test="username"]')).toBe(true)
  })

  it('warns when no source directory is mounted and the restore directory is not writable', async () => {
    mockApi(routes({ 'GET /setup/status': () => status({ sources: [], restoreWritable: false }) }))
    const { wrapper } = await mountView(SetupView, '/setup')
    await fillAll(wrapper)
    expect(wrapper.get('[data-test="no-sources"]').text()).toContain('/sources 下还没有挂载任何目录')
    expect(wrapper.get('[data-test="restore"]').text()).toContain('/restore 不可写')
  })

  it('locks the code input after too many wrong codes', async () => {
    mockApi(routes({ 'GET /setup/status': () => status({ codeLocked: true }) }))
    const { wrapper } = await mountView(SetupView, '/setup')
    expect(errorText(wrapper)).toContain('已经作废')
    expect(wrapper.get('[data-test="code"] input').attributes('disabled')).toBeDefined()
  })

  it('sends an instance that is already set up to the login page', async () => {
    mockApi(routes({ 'GET /setup/status': () => json(200, { setupRequired: false }) }))
    const { router } = await mountView(SetupView, '/setup')
    expect(router.currentRoute.value.name).toBe('login')
  })
})
