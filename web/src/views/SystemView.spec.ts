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
})
