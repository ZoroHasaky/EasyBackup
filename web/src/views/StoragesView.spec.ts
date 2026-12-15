import { flushPromises } from '@vue/test-utils'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { apiError, json, mockApi, mountView, type Handler } from '@/test/utils'
import StoragesView from './StoragesView.vue'

const storage = (over: Record<string, unknown> = {}) => ({
  id: '6f1c2a5e-8f0b-4c3d-9e2a-1b7d5c4a3f20',
  name: '阿里云 OSS',
  type: 's3',
  summary: 'oss-cn-hangzhou.aliyuncs.com / nas',
  s3: {
    preset: 'aliyun',
    endpoint: 'https://oss-cn-hangzhou.aliyuncs.com',
    region: 'oss-cn-hangzhou',
    bucket: 'nas',
    accessKey: 'AKID',
    bucketLookup: 'dns',
  },
  basePath: 'restic',
  proxy: '',
  tpsLimit: 0,
  secretSet: true,
  repositories: 1,
  createdAt: '2026-12-15T00:00:00Z',
  updatedAt: '2026-12-15T00:00:00Z',
  ...over,
})

function routes(over: Record<string, Handler> = {}): Record<string, Handler> {
  return {
    'GET /storages': () => json(200, [storage()]),
    ...over,
  }
}

// 对话框渲染在 body 下（teleport），从 document 里找
const $ = (sel: string) => document.querySelector(sel) as HTMLElement | null
async function setInput(sel: string, value: string) {
  const el = document.querySelector(`${sel} input, ${sel} textarea`) as HTMLInputElement
  el.value = value
  el.dispatchEvent(new Event('input', { bubbles: true }))
  await flushPromises()
}
async function click(sel: string) {
  $(sel)!.click()
  await flushPromises()
}

describe('StoragesView', () => {
  afterEach(() => {
    vi.unstubAllGlobals()
    document.body.innerHTML = ''
  })

  it('lists storages and tests a saved one', async () => {
    mockApi(
      routes({
        'POST /storages/6f1c2a5e-8f0b-4c3d-9e2a-1b7d5c4a3f20/test': () =>
          json(200, {
            ok: false,
            message: 'restic exited with code 1: Fatal: Access Denied.',
            durationMs: 120,
          }),
      }),
    )
    const { wrapper } = await mountView(StoragesView, '/storages')
    const row = wrapper.get('[data-test="storage-6f1c2a5e-8f0b-4c3d-9e2a-1b7d5c4a3f20"]')
    expect(row.text()).toContain('阿里云 OSS')
    expect(row.text()).toContain('oss-cn-hangzhou.aliyuncs.com / nas / restic')
    expect(row.text()).toContain('1 个仓库')
    await row.get('[data-test^="test-"]').trigger('click')
    await flushPromises()
    expect(wrapper.get('[data-test^="result-"]').text()).toContain('Access Denied')
  })

  it('adds an S3 storage: tests first, then saves', async () => {
    const calls = mockApi(
      routes({
        'GET /storages': () => json(200, []),
        'POST /storages/test': () => json(200, { ok: true, message: '', durationMs: 80 }),
        'POST /storages': () => json(201, storage()),
      }),
    )
    const { wrapper } = await mountView(StoragesView, '/storages')
    await wrapper.get('[data-test="add-storage"]').trigger('click')
    await flushPromises()
    await click('[data-test="type-s3"]')
    await setInput('[data-test="name"]', '阿里云 OSS')
    await setInput('[data-test="endpoint"]', 'oss-cn-hangzhou.aliyuncs.com')
    await setInput('[data-test="bucket"]', 'nas')
    await setInput('[data-test="access-key"]', 'AKID')
    await setInput('[data-test="secret-key"]', 'wJalr-secret')
    await click('[data-test="save"]')
    const test = calls.find((r) => r.url.endsWith('/storages/test'))
    const body = await test?.json()
    expect(body).toMatchObject({
      name: '阿里云 OSS',
      type: 's3',
      secretKey: 'wJalr-secret',
      s3: { preset: 'aws', bucket: 'nas' },
    })
    expect(calls.some((r) => r.method === 'POST' && r.url.endsWith('/api/v1/storages'))).toBe(true)
  })

  it('asks before saving a storage that failed the test', async () => {
    const calls = mockApi(
      routes({
        'POST /storages/test': () => json(200, { ok: false, message: '401 Unauthorized', durationMs: 50 }),
        'POST /storages': () => json(201, storage({ type: 'webdav' })),
      }),
    )
    const { wrapper } = await mountView(StoragesView, '/storages')
    await wrapper.get('[data-test="add-storage"]').trigger('click')
    await flushPromises()
    await click('[data-test="type-webdav"]')
    await setInput('[data-test="name"]', '坚果云')
    await setInput('[data-test="url"]', 'https://dav.jianguoyun.com/dav')
    await click('[data-test="save"]')
    expect($('[data-test="test-result"]')?.textContent).toContain('401 Unauthorized')
    // 弹出确认，还没有保存
    expect(document.body.textContent).toContain('测试没有通过')
    expect(calls.some((r) => r.method === 'POST' && r.url.endsWith('/api/v1/storages'))).toBe(false)
  })

  it('shows which field the server rejected', async () => {
    mockApi(
      routes({
        'POST /storages/test': () => apiError(400, 'bad_request', { field: 'endpoint' }),
      }),
    )
    const { wrapper } = await mountView(StoragesView, '/storages')
    await wrapper.get('[data-test="add-storage"]').trigger('click')
    await flushPromises()
    await click('[data-test="type-s3"]')
    await click('[data-test="test"]')
    expect($('[data-test="error"]')?.textContent).toContain('endpoint')
  })

  it('explains why a storage in use cannot be deleted', async () => {
    mockApi(
      routes({
        'DELETE /storages/6f1c2a5e-8f0b-4c3d-9e2a-1b7d5c4a3f20': () =>
          apiError(409, 'storage_in_use', { repositories: 1 }),
      }),
    )
    const { wrapper } = await mountView(StoragesView, '/storages')
    await wrapper.get('[data-test^="delete-"]').trigger('click')
    await flushPromises()
    const confirm = [...document.querySelectorAll('.n-dialog .n-button')].find((b) =>
      b.textContent?.includes('删除'),
    ) as HTMLElement
    confirm.click()
    await flushPromises()
    expect(document.body.textContent).toContain('还有 1 个仓库在用这个存储')
  })
})
