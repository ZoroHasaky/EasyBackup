import { flushPromises } from '@vue/test-utils'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { apiError, json, mockApi, mountView, type Handler } from '@/test/utils'
import RepositoryDetailView from './RepositoryDetailView.vue'

const RID = '9a2b3c4d-1111-4c3d-9e2a-1b7d5c4a3f21'
const PID = '1a2b3c4d-1111-4c3d-9e2a-1b7d5c4a3f20'
const RUN = '7c1d2e3f-2222-4c3d-9e2a-1b7d5c4a3f21'
const SID = 'a'.repeat(64)

const repo = (over: Record<string, unknown> = {}) => ({
  id: RID,
  name: 'oss-main',
  storageId: RID,
  storageName: '阿里云',
  storageType: 's3',
  path: 'nas',
  url: 's3:https://oss-cn-hangzhou.aliyuncs.com/nas/nas',
  options: { connections: 4 },
  pruneCron: '0 3 * * 0',
  checkCron: '0 3 * * 6',
  checkReadPercent: 0,
  stats: { totalSize: 5 * 1024 ** 3, totalUncompressedSize: 8 * 1024 ** 3, snapshotsCount: 2 },
  lastCheckAt: '2026-12-14T19:00:00Z',
  lastCheckStatus: 'ok',
  nextPruneAt: '2026-12-20T03:00:00+08:00',
  nextCheckAt: '2026-12-19T03:00:00+08:00',
  plans: 1,
  createdAt: '',
  updatedAt: '',
  ...over,
})
const snapshot = (short: string, planId?: string) => ({
  id: short === 'aaaaaaaa' ? SID : short.padEnd(64, '0'),
  shortId: short,
  repositoryId: RID,
  time: '2026-12-15T02:01:00Z',
  hostname: 'nas',
  paths: ['/sources/photos'],
  tags: [],
  planId,
  pinned: false,
  summary: {
    filesNew: 3,
    filesChanged: 1,
    filesUnmodified: 9,
    dataAdded: 2048,
    totalFilesProcessed: 13,
    totalBytesProcessed: 3 * 1024 ** 2,
  },
})

function routes(over: Record<string, Handler> = {}): Record<string, Handler> {
  return {
    [`GET /repositories/${RID}`]: () => json(200, repo()),
    [`GET /repositories/${RID}/snapshots`]: () =>
      json(200, [snapshot('aaaaaaaa', PID), snapshot('bbbbbbbb')]),
    'GET /plans': () => json(200, [{ id: PID, name: '照片' }]),
    'GET /runs': () => json(200, []),
    ...over,
  }
}

const $ = (sel: string) => document.querySelector(sel) as HTMLElement | null
async function click(sel: string) {
  $(sel)!.click()
  await flushPromises()
}

describe('RepositoryDetailView', () => {
  afterEach(() => {
    vi.unstubAllGlobals()
    document.body.innerHTML = ''
  })

  it('shows the summary, maintenance and all snapshots', async () => {
    mockApi(routes())
    const { wrapper } = await mountView(RepositoryDetailView, `/repositories/${RID}`)
    expect(wrapper.get('[data-test="repo-size"]').text()).toBe('5.0 GB')
    expect(wrapper.get('[data-test="check-state"]').text()).toContain('校验通过')
    expect(wrapper.get('[data-test="maintenance"]').text()).toContain('下次 2026-12-20 03:00')
    expect(wrapper.get('[data-test="snapshot-aaaaaaaa"]').text()).toContain('照片')
    expect(wrapper.get('[data-test="snapshot-bbbbbbbb"]').text()).toContain('不属于任何任务')
  })

  it('warns when the last check failed', async () => {
    mockApi(routes({ [`GET /repositories/${RID}`]: () => json(200, repo({ lastCheckStatus: 'failed' })) }))
    const { wrapper } = await mountView(RepositoryDetailView, `/repositories/${RID}`)
    expect(wrapper.get('[data-test="check-failed"]').text()).toContain('发现了问题')
  })

  it('starts a prune and saves the maintenance settings', async () => {
    const calls = mockApi(
      routes({
        [`POST /repositories/${RID}/prune`]: () =>
          json(202, {
            id: RUN,
            kind: 'prune',
            trigger: 'manual',
            repositoryId: RID,
            status: 'queued',
            queuedAt: '2026-12-15T05:00:00Z',
            summary: {},
          }),
        [`PUT /repositories/${RID}`]: () => json(200, repo({ checkReadPercent: 5 })),
      }),
    )
    const { wrapper } = await mountView(RepositoryDetailView, `/repositories/${RID}`)
    await click('[data-test="prune"]')
    expect(calls.some((r) => r.method === 'POST' && r.url.endsWith('/prune'))).toBe(true)
    expect(wrapper.get('[data-test="prune"]').attributes('disabled')).toBeDefined()
    const input = document.querySelector('[data-test="read-percent"] input') as HTMLInputElement
    input.value = '5'
    input.dispatchEvent(new Event('input', { bubbles: true }))
    await flushPromises()
    await click('[data-test="save"]')
    const body = await calls.find((r) => r.method === 'PUT')!.json()
    expect(body).toMatchObject({
      name: 'oss-main',
      pruneCron: '0 3 * * 0',
      checkReadPercent: 5,
      options: { connections: 4 },
    })
  })

  it('downloads a snapshot as a zip after checking the repository is free', async () => {
    const calls = mockApi(
      routes({
        [`GET /repositories/${RID}/snapshots/${SID}/download`]: () => new Response(null, { status: 204 }),
      }),
    )
    const clicked: string[] = []
    const spy = vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(function (
      this: HTMLAnchorElement,
    ) {
      clicked.push(this.getAttribute('href') ?? '')
    })
    await mountView(RepositoryDetailView, `/repositories/${RID}`)
    await click('[data-test="download-aaaaaaaa"]')
    expect($('[data-test="download-size"]')?.textContent).toContain('3.0 MB')
    await click('[data-test="format-tar"]')
    expect($('[data-test="format-help"]')?.textContent).toContain('符号链接')
    await click('[data-test="start-download"]')
    const check = new URL(calls.find((r) => r.url.includes('/download'))!.url)
    expect(check.searchParams.get('check')).toBe('true')
    expect(check.searchParams.get('format')).toBe('tar')
    expect(clicked).toEqual([`/api/v1/repositories/${RID}/snapshots/${SID}/download?format=tar`])
    spy.mockRestore()
  })

  it('shows why a download cannot start', async () => {
    mockApi(
      routes({
        [`GET /repositories/${RID}/snapshots/${SID}/download`]: () => apiError(409, 'repository_busy'),
      }),
    )
    const spy = vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => {})
    await mountView(RepositoryDetailView, `/repositories/${RID}`)
    await click('[data-test="download-aaaaaaaa"]')
    await click('[data-test="start-download"]')
    expect($('[data-test="download-dialog"] [data-test="error"]')?.textContent).toContain('正在运行别的操作')
    expect(spy).not.toHaveBeenCalled()
    spy.mockRestore()
  })

  it('restores to a new directory and opens the run', async () => {
    const calls = mockApi(
      routes({
        [`GET /repositories/${RID}/snapshots/${SID}/restore`]: () =>
          json(200, {
            snapshot: snapshot('aaaaaaaa', PID),
            totalSize: 3 * 1024 ** 2,
            newTarget: '/restore/照片-20261215-100100-aaaaaaaa',
            restoreFree: 1024 ** 2,
            sourcesWritable: false,
            sourceFree: 10 * 1024 ** 3,
          }),
        [`POST /repositories/${RID}/snapshots/${SID}/restore`]: () =>
          json(202, {
            id: RUN,
            kind: 'restore',
            trigger: 'manual',
            status: 'queued',
            queuedAt: '2026-12-15T05:00:00Z',
            summary: {},
          }),
      }),
    )
    const { router } = await mountView(RepositoryDetailView, `/repositories/${RID}`)
    await click('[data-test="restore-aaaaaaaa"]')
    expect($('[data-test="restore-size"]')?.textContent).toContain('3.0 MB')
    expect($('[data-test="new-target"]')?.textContent).toContain('/restore/照片-20261215-100100-aaaaaaaa')
    // 可用空间比快照小：警告，但仍然可以恢复
    expect($('[data-test="not-enough"]')).not.toBeNull()
    // 原位置：源目录只读时不能选
    await click('[data-test="target-original"]')
    expect($('[data-test="original-read-only"]')).not.toBeNull()
    expect($('[data-test="start-restore"]')?.hasAttribute('disabled')).toBe(true)
    await click('[data-test="target-new"]')
    await click('[data-test="verify"] input, [data-test="verify"]')
    await click('[data-test="start-restore"]')
    const body = await calls.find((r) => r.method === 'POST' && r.url.endsWith('/restore'))!.json()
    expect(body).toEqual({ target: 'new', verify: true })
    expect(router.currentRoute.value.path).toBe(`/runs/${RUN}`)
  })

  it('needs a confirmation to restore to the original location', async () => {
    const calls = mockApi(
      routes({
        [`GET /repositories/${RID}/snapshots/${SID}/restore`]: () =>
          json(200, {
            snapshot: snapshot('aaaaaaaa', PID),
            totalSize: 1024,
            newTarget: '/restore/x',
            restoreFree: -1,
            sourcesWritable: true,
            sourceFree: 1024 ** 3,
          }),
        [`POST /repositories/${RID}/snapshots/${SID}/restore`]: () => apiError(409, 'sources_read_only'),
      }),
    )
    await mountView(RepositoryDetailView, `/repositories/${RID}`)
    await click('[data-test="restore-aaaaaaaa"]')
    expect($('[data-test="free"]')?.textContent).toContain('读不到可用空间')
    await click('[data-test="target-original"]')
    expect($('[data-test="original-warning"]')?.textContent).toContain('会覆盖')
    expect($('[data-test="start-restore"]')?.hasAttribute('disabled')).toBe(true)
    await click('[data-test="confirm-original"]')
    await click('[data-test="start-restore"]')
    expect(await calls.find((r) => r.method === 'POST' && r.url.endsWith('/restore'))!.json()).toEqual({
      target: 'original',
      verify: false,
    })
    expect($('[data-test="restore-dialog"] [data-test="error"]')?.textContent).toContain('只读挂载')
  })
})
