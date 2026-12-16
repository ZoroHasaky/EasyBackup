import { flushPromises } from '@vue/test-utils'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { useSessionStore } from '@/stores/session'
import { apiError, json, mockApi, mountView, systemInfo, type Handler } from '@/test/utils'
import SystemView from './SystemView.vue'

const CH = '3c1d2e3f-2222-4c3d-9e2a-1b7d5c4a3f21'

const status = (over: Record<string, unknown> = {}) => ({
  version: '0.4.0',
  resticVersion: 'restic 0.20.0',
  rcloneVersion: 'rclone v1.76.1',
  timezone: 'Asia/Shanghai',
  sourceRoot: '/sources',
  sources: [
    { name: 'photos', readOnly: true },
    { name: 'docs', readOnly: false },
  ],
  restoreRoot: '/restore',
  restoreWritable: true,
  restoreFree: 200 * 1024 ** 3,
  dataDir: '/data',
  data: { size: 3 * 1024 ** 2, complete: true, free: 100 * 1024 ** 3 },
  cacheDir: '/cache',
  cache: { size: 2 * 1024 ** 3, complete: false, free: -1 },
  masterKeySource: 'generated',
  ...over,
})

function routes(over: Record<string, Handler> = {}): Record<string, Handler> {
  return {
    'GET /system/status': () => json(200, status()),
    'GET /settings': () =>
      json(200, {
        instanceName: 'NAS',
        concurrency: 1,
        logRetentionDays: 30,
        maintenanceChannels: [CH, 'gone'],
      }),
    'GET /notify/channels': () => json(200, [{ id: CH, name: '邮件', type: 'smtp', enabled: true }]),
    'GET /tokens': () => json(200, []),
    ...over,
  }
}

async function fill(sel: string, value: string) {
  const el = document.querySelector(`${sel} input`) as HTMLInputElement
  el.value = value
  el.dispatchEvent(new Event('input', { bubbles: true }))
  await flushPromises()
}

describe('SystemView', () => {
  afterEach(() => {
    vi.unstubAllGlobals()
    document.body.innerHTML = ''
  })

  it('shows the instance, directories and master key', async () => {
    mockApi(routes())
    const { wrapper } = await mountView(SystemView, '/system')
    expect(wrapper.get('[data-test="timezone"]').text()).toBe('Asia/Shanghai')
    expect(wrapper.get('[data-test="instance"]').text()).toContain('restic 0.20.0')
    expect(wrapper.get('[data-test="mount-photos"]').text()).toContain('只读')
    expect(wrapper.get('[data-test="mount-docs"]').text()).toContain('可写')
    expect(wrapper.get('[data-test="restore-dir"]').text()).toContain('可用 200 GB')
    expect(wrapper.get('[data-test="data-dir"]').text()).toContain('占用 3.0 MB')
    expect(wrapper.get('[data-test="cache-dir"]').text()).toContain('至少 2.0 GB')
    expect(wrapper.get('[data-test="cache-dir"]').text()).toContain('读不到可用空间')
    expect(wrapper.get('[data-test="master-key"]').text()).toContain('首次启动时生成')
  })

  it('saves the settings and updates the instance name in the header', async () => {
    const calls = mockApi(
      routes({
        'PUT /settings': async (req) => json(200, await req.json()),
      }),
    )
    const { pinia } = await mountView(SystemView, '/system')
    const session = useSessionStore(pinia)
    session.info = systemInfo({ name: 'NAS' }) as never
    await fill('[data-test="instance-name"]', ' 家里的 NAS ')
    await fill('[data-test="concurrency"]', '3')
    ;(document.querySelector('[data-test="save"]') as HTMLElement).click()
    await flushPromises()
    const body = await calls.find((r) => r.method === 'PUT')!.json()
    // 已删除的渠道不再提交
    expect(body).toEqual({
      instanceName: '家里的 NAS',
      concurrency: 3,
      logRetentionDays: 30,
      maintenanceChannels: [CH],
    })
    expect((session.info as { name?: string } | undefined)?.name).toBe('家里的 NAS')
  })

  it('shows the field error from the server', async () => {
    mockApi(routes({ 'PUT /settings': () => apiError(400, 'bad_request', { field: 'concurrency' }) }))
    await mountView(SystemView, '/system')
    ;(document.querySelector('[data-test="save"]') as HTMLElement).click()
    await flushPromises()
    expect(document.querySelector('[data-test="save-error"]')).not.toBeNull()
  })

  it('creates an API token, shows it once and revokes it', async () => {
    const TK = '6a0f8c1e-3333-4b2a-8f1d-2e9c7b5a4d10'
    const token = { id: TK, name: '同步脚本', prefix: 'ebk_AbC123', createdAt: Date.UTC(2026, 11, 16, 1, 0) }
    let list: unknown[] = []
    const calls = mockApi(
      routes({
        'GET /tokens': () => json(200, list),
        'POST /tokens': async (req) => {
          const { name } = await req.json()
          list = [{ ...token, name }]
          return json(201, { ...token, name, token: 'ebk_AbC123xyz' })
        },
        [`DELETE /tokens/${TK}`]: () => {
          list = []
          return new Response(null, { status: 204 })
        },
      }),
    )
    await mountView(SystemView, '/system')
    expect(document.querySelector('[data-test="token-empty"]')).not.toBeNull()
    ;(document.querySelector('[data-test="token-new"]') as HTMLElement).click()
    await flushPromises()
    await fill('[data-test="token-name"]', ' 同步脚本 ')
    ;(document.querySelector('[data-test="token-create"]') as HTMLElement).click()
    await flushPromises()
    expect(await calls.find((r) => r.method === 'POST')!.json()).toEqual({ name: '同步脚本' })
    const shown = document.querySelector('[data-test="token-value"] input') as HTMLInputElement
    expect(shown.value).toBe('ebk_AbC123xyz')
    // 列表里只有前缀，按容器的时区显示时间
    const row = document.querySelector('[data-test="token-同步脚本"]')!
    expect(row.textContent).toContain('ebk_AbC123…')
    expect(row.textContent).toContain('2026-12-16 09:00')
    expect(row.textContent).toContain('还没用过')
    ;(document.querySelector('[data-test="token-done"]') as HTMLElement).click()
    await flushPromises()

    ;(row.querySelector('[data-test="token-revoke"]') as HTMLElement).click()
    await flushPromises()
    const confirm = [...document.querySelectorAll('.n-dialog .n-button')].find((b) =>
      b.textContent?.includes('吊销'),
    )
    ;(confirm as HTMLElement).click()
    await flushPromises()
    expect(calls.some((r) => r.method === 'DELETE')).toBe(true)
    expect(document.querySelector('[data-test="token-empty"]')).not.toBeNull()
  })

  it('shows why a token could not be created', async () => {
    mockApi(routes({ 'POST /tokens': () => apiError(409, 'token_name_taken') }))
    await mountView(SystemView, '/system')
    ;(document.querySelector('[data-test="token-new"]') as HTMLElement).click()
    await flushPromises()
    await fill('[data-test="token-name"]', 'x')
    ;(document.querySelector('[data-test="token-create"]') as HTMLElement).click()
    await flushPromises()
    expect(document.querySelector('[data-test="token-error"]')?.textContent).toContain('同名的令牌')
  })
})
