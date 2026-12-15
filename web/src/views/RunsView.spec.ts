import { flushPromises } from '@vue/test-utils'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { useLiveStore } from '@/stores/live'
import { useProgressStore } from '@/stores/progress'
import { json, mockApi, mountView, type Handler } from '@/test/utils'
import PlanDetailView from './PlanDetailView.vue'
import RunDetailView from './RunDetailView.vue'
import RunsView from './RunsView.vue'

const PID = '1a2b3c4d-1111-4c3d-9e2a-1b7d5c4a3f20'
const R1 = '9a2b3c4d-1111-4c3d-9e2a-1b7d5c4a3f21'
const R2 = '9a2b3c4d-1111-4c3d-9e2a-1b7d5c4a3f22'
const RUN1 = '7c1d2e3f-2222-4c3d-9e2a-1b7d5c4a3f21'
const RUN2 = '7c1d2e3f-2222-4c3d-9e2a-1b7d5c4a3f22'
const SID = 'a'.repeat(64)

const run = (id: string, repositoryId: string, status: string, over: Record<string, unknown> = {}) => ({
  id,
  kind: 'backup',
  trigger: 'schedule',
  planId: PID,
  repositoryId,
  groupId: 'g1',
  status,
  queuedAt: id === RUN1 ? '2026-12-15T02:00:00.000Z' : '2026-12-15T02:00:00.001Z',
  startedAt: '2026-12-15T02:00:01Z',
  finishedAt: status === 'running' ? undefined : '2026-12-15T02:01:13Z',
  summary: { backup: { files_new: 3, data_added: 3 * 1024 * 1024 } },
  ...over,
})
const plans = [{ id: PID, name: '照片' }]
const repos = [
  { id: R1, name: 'oss-main', storageType: 's3' },
  { id: R2, name: 'jianguo', storageType: 'webdav' },
]

const $ = (sel: string) => document.querySelector(sel) as HTMLElement | null
async function click(sel: string) {
  $(sel)!.click()
  await flushPromises()
}

describe('RunsView', () => {
  afterEach(() => {
    vi.unstubAllGlobals()
    document.body.innerHTML = ''
  })

  function routes(over: Record<string, Handler> = {}): Record<string, Handler> {
    return {
      'GET /runs': () =>
        json(200, [
          run(RUN2, R2, 'failed', { summary: {}, error: 'connection refused' }),
          run(RUN1, R1, 'success'),
        ]),
      'GET /plans': () => json(200, plans),
      'GET /repositories': () => json(200, repos),
      ...over,
    }
  }

  it('groups the targets of one plan run, partial overall', async () => {
    mockApi(routes())
    const { wrapper } = await mountView(RunsView, '/runs')
    const row = wrapper.get(`[data-test="run-row-${RUN1}"]`)
    expect(row.text()).toContain('部分成功')
    expect(row.text()).toContain('照片 · 2 个目标')
    expect(row.text()).toContain('定时')
    expect(row.text()).toContain('1 分 12 秒')
    expect(row.text()).toContain('新增 3 个文件 · 3.0 MB')
    await click(`[data-test="expand-${RUN1}"]`)
    expect($(`[data-test="run-child-${RUN1}"]`)?.textContent).toContain('oss-main')
    expect($(`[data-test="run-child-${RUN2}"]`)?.textContent).toContain('connection refused')
  })

  it('filters by kind through the query', async () => {
    const calls = mockApi(routes())
    const { router } = await mountView(RunsView, '/runs')
    await click('[data-test="kind-selftest"]')
    await router.isReady()
    await flushPromises()
    expect(router.currentRoute.value.query.kind).toBe('selftest')
    expect(calls.some((r) => r.url.includes('/runs?') && r.url.includes('kind=selftest'))).toBe(true)
  })

  it('adds pushed runs at the top', async () => {
    mockApi(routes({ 'GET /runs': () => json(200, []) }))
    const { wrapper, pinia } = await mountView(RunsView, '/runs')
    expect(wrapper.find('[data-test="runs-empty"]').exists()).toBe(true)
    useLiveStore(pinia).emit({
      type: 'run.updated',
      data: run(RUN1, R1, 'running', { groupId: undefined }) as never,
    })
    await flushPromises()
    expect(wrapper.get(`[data-test="run-row-${RUN1}"]`).text()).toContain('运行中')
  })
})

describe('PlanDetailView', () => {
  afterEach(() => {
    vi.unstubAllGlobals()
    document.body.innerHTML = ''
  })

  const snapshot = (repositoryId: string, short: string, pinned = false) => ({
    id: short.padEnd(64, '0'),
    shortId: short,
    repositoryId,
    time: '2026-12-15T02:01:00Z',
    hostname: 'nas',
    paths: ['/sources/photos'],
    tags: [],
    planId: PID,
    pinned,
    summary: {
      filesNew: 3,
      filesChanged: 1,
      filesUnmodified: 10,
      dataAdded: 2048,
      totalFilesProcessed: 14,
      totalBytesProcessed: 9999,
    },
  })

  it('shows the versions of each target and pins one', async () => {
    let pinned = false
    const calls = mockApi({
      [`GET /plans/${PID}`]: () =>
        json(200, {
          id: PID,
          name: '照片',
          enabled: true,
          sources: ['photos'],
          excludes: [],
          options: {},
          cron: '0 2 * * *',
          retention: { last: 2 },
          notify: { channels: ['c1', 'gone'], events: ['warning', 'failed'] },
          targets: [
            { repositoryId: R1, repositoryName: 'oss-main' },
            { repositoryId: R2, repositoryName: 'jianguo' },
          ],
          createdAt: '',
          updatedAt: '',
        }),
      'GET /repositories': () => json(200, repos),
      [`GET /plans/${PID}/snapshots`]: () =>
        json(200, [snapshot(R1, 'aaaa1111', pinned), snapshot(R1, 'bbbb2222'), snapshot(R2, 'cccc3333')]),
      'GET /runs': () => json(200, []),
      'GET /notify/channels': () => json(200, [{ id: 'c1', name: '钉钉群', type: 'dingtalk' }]),
      'GET /fs': () => json(200, { root: '/sources', path: '', entries: [] }),
      [`POST /repositories/${R1}/snapshots/${'aaaa1111'.padEnd(64, '0')}/pin`]: () => {
        pinned = true
        return json(200, snapshot(R1, 'dddd4444', true))
      },
    })
    const { wrapper } = await mountView(PlanDetailView, `/plans/${PID}`)
    expect(wrapper.get('[data-test="plan-title"]').text()).toBe('照片')
    // 已删除的渠道不列出
    expect(wrapper.get('[data-test="notify-summary"]').text()).toBe('有警告或部分成功、失败时通知 钉钉群')
    expect(wrapper.text()).toContain('最近 2 个')
    expect(wrapper.findAll('[data-test^="snapshot-"]').length).toBe(2)
    expect(wrapper.get('[data-test="snapshot-aaaa1111"]').text()).toContain('新增 3 · 修改 1')
    await click(`[data-test="tab-${R2}"]`)
    expect(wrapper.findAll('[data-test^="snapshot-"]').length).toBe(1)
    await click(`[data-test="tab-${R1}"]`)
    await click('[data-test="pin-aaaa1111"]')
    expect(calls.some((r) => r.url.endsWith('/pin'))).toBe(true)
    expect(document.body.textContent).toContain('快照 ID 变成了 dddd4444')
    expect(wrapper.findAll('[data-test="pinned"]').length).toBe(1)
  })
})

describe('RunDetailView', () => {
  afterEach(() => {
    vi.unstubAllGlobals()
    document.body.innerHTML = ''
  })

  it('shows live progress, then the stats and the log', async () => {
    let status = 'running'
    mockApi({
      [`GET /runs/${RUN1}`]: () =>
        json(
          200,
          run(
            RUN1,
            R1,
            status,
            status === 'running' ? { summary: {}, finishedAt: undefined } : { snapshotId: SID },
          ),
        ),
      'GET /plans': () => json(200, plans),
      'GET /repositories': () => json(200, repos),
      'GET /runs': () => json(200, [run(RUN1, R1, status)]),
      [`GET /runs/${RUN1}/log`]: () =>
        new Response('2026-12-15 02:00:01 backup started (schedule)\n', {
          headers: { 'Content-Type': 'text/plain', 'X-Log-Size': '46' },
        }),
    })
    const { wrapper, pinia } = await mountView(RunDetailView, `/runs/${RUN1}`)
    useProgressStore(pinia).start()
    expect(wrapper.get('[data-test="run-title"]').text()).toContain('备份 · 照片 → oss-main')
    expect(wrapper.find('[data-test="cancel"]').exists()).toBe(true)
    useLiveStore(pinia).emit({
      type: 'run.progress',
      data: {
        id: RUN1,
        percent: 0.42,
        bytesDone: 1024,
        totalBytes: 4096,
        filesDone: 2,
        totalFiles: 5,
        currentFiles: ['/sources/photos/a.jpg'],
      },
    })
    await flushPromises()
    expect(wrapper.get('[data-test="progress"]').text()).toContain('42%')
    expect(wrapper.get('[data-test="progress"]').text()).toContain('/sources/photos/a.jpg')
    expect(wrapper.get('[data-test="run-log"]').text()).toContain('backup started')

    status = 'success'
    useLiveStore(pinia).emit({
      type: 'run.updated',
      data: run(RUN1, R1, 'success', {
        snapshotId: SID,
        summary: {
          backup: {
            files_new: 3,
            files_changed: 1,
            files_unmodified: 9,
            data_added: 3145728,
            data_added_packed: 3000000,
            total_bytes_processed: 9,
          },
          removed: 1,
        },
      }) as never,
    })
    await flushPromises()
    expect(wrapper.find('[data-test="progress"]').exists()).toBe(false)
    expect(wrapper.get('[data-test="data-added"]').text()).toBe('3.0 MB')
    expect(wrapper.text()).toContain('保留策略删除了 1 个旧快照')
    expect(wrapper.find('[data-test="cancel"]').exists()).toBe(false)
  })
})
