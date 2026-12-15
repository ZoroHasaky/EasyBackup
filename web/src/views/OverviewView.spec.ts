import { flushPromises } from '@vue/test-utils'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { useLiveStore } from '@/stores/live'
import { useProgressStore } from '@/stores/progress'
import { json, mockApi, mountView, type Handler } from '@/test/utils'
import OverviewView from './OverviewView.vue'

const PID = '1a2b3c4d-1111-4c3d-9e2a-1b7d5c4a3f20'
const R1 = '9a2b3c4d-1111-4c3d-9e2a-1b7d5c4a3f21'
const RUN1 = '7c1d2e3f-2222-4c3d-9e2a-1b7d5c4a3f21'
const RUN2 = '7c1d2e3f-2222-4c3d-9e2a-1b7d5c4a3f22'

const run = (id: string, status: string, over: Record<string, unknown> = {}) => ({
  id,
  kind: 'backup',
  trigger: 'schedule',
  planId: PID,
  repositoryId: R1,
  status,
  queuedAt: '2026-12-15T02:00:00Z',
  startedAt: '2026-12-15T02:00:01Z',
  finishedAt: status === 'running' ? undefined : '2026-12-15T02:01:13Z',
  summary: {},
  ...over,
})

const overview = (over: Record<string, unknown> = {}) => ({
  plans: { total: 3, enabled: 2 },
  last24h: { success: 5, warning: 1, failed: 2 },
  totalSize: 5 * 1024 ** 3,
  repositories: 1,
  nextRun: { planId: PID, planName: '照片', at: '2026-12-16T02:00:00+08:00' },
  alerts: [
    {
      kind: 'plan_failed',
      id: PID,
      name: '照片',
      groupId: 'g1',
      status: 'failed',
      at: '2026-12-15T02:01:13Z',
    },
    { kind: 'kit_missing', id: R1, name: 'oss-main' },
  ],
  active: [run(RUN1, 'running')],
  ...over,
})

function routes(over: Record<string, Handler> = {}): Record<string, Handler> {
  return {
    'GET /overview': () => json(200, overview()),
    'GET /runs': () => json(200, [run(RUN2, 'failed', { error: 'boom' })]),
    'GET /repositories': () =>
      json(200, [
        {
          id: R1,
          name: 'oss-main',
          storageName: '阿里云',
          stats: { totalSize: 5 * 1024 ** 3, totalUncompressedSize: 0, snapshotsCount: 12 },
          lastCheckAt: '2026-12-14T19:00:00Z',
          lastCheckStatus: 'failed',
        },
      ]),
    'GET /plans': () => json(200, [{ id: PID, name: '照片' }]),
    ...over,
  }
}

describe('OverviewView', () => {
  afterEach(() => {
    vi.unstubAllGlobals()
    document.body.innerHTML = ''
  })

  it('shows the stats, alerts, active runs with progress, recent runs and repositories', async () => {
    mockApi(routes())
    const { wrapper, pinia } = await mountView(OverviewView, '/overview')
    useProgressStore(pinia).start()
    expect(wrapper.get('[data-test="stat-plans"]').text()).toContain('2 / 3')
    expect(wrapper.get('[data-test="stat-runs"]').text()).toMatch(/5\s*1\s*2/)
    expect(wrapper.get('[data-test="stat-size"]').text()).toContain('5.0 GB')
    expect(wrapper.get('[data-test="stat-next"]').text()).toContain('照片')
    expect(wrapper.get(`[data-test="alert-plan_failed-${PID}"]`).text()).toContain('任务“照片”')
    expect(wrapper.get(`[data-test="alert-kit_missing-${R1}"]`).text()).toContain('恢复凭据')
    expect(wrapper.get(`[data-test="active-${RUN1}"]`).text()).toContain('照片 → oss-main')
    useLiveStore(pinia).emit({
      type: 'run.progress',
      data: {
        id: RUN1,
        percent: 0.42,
        bytesDone: 1024,
        totalBytes: 4096,
        currentFiles: ['/sources/photos/a.jpg'],
      },
    })
    await flushPromises()
    expect(wrapper.get(`[data-test="progress-${RUN1}"]`).text()).toContain('42%')
    expect(wrapper.get(`[data-test="bytes-${RUN1}"]`).text()).toContain('1.0 KB / 4.0 KB')
    expect(wrapper.get(`[data-test="run-row-${RUN2}"]`).text()).toContain('失败')
    expect(wrapper.get(`[data-test="repo-${R1}"]`).text()).toContain('12 个快照')
    expect(wrapper.get(`[data-test="repo-${R1}"]`).text()).toContain('校验发现问题')
  })

  it('reloads when a run finishes', async () => {
    let n = 0
    const calls = mockApi(
      routes({
        'GET /overview': () => {
          n++
          return json(200, overview(n > 1 ? { active: [], alerts: [] } : {}))
        },
      }),
    )
    vi.useFakeTimers()
    const { wrapper, pinia } = await mountView(OverviewView, '/overview')
    expect(wrapper.find('[data-test="active"]').exists()).toBe(true)
    useLiveStore(pinia).emit({ type: 'run.updated', data: run(RUN1, 'success') as never })
    useLiveStore(pinia).emit({ type: 'run.updated', data: run(RUN1, 'success') as never })
    await vi.advanceTimersByTimeAsync(400)
    vi.useRealTimers()
    await flushPromises()
    // 两个事件合并成一次刷新
    expect(calls.filter((r) => r.url.endsWith('/overview')).length).toBe(2)
    expect(wrapper.find('[data-test="active"]').exists()).toBe(false)
    expect(wrapper.find('[data-test="alerts"]').exists()).toBe(false)
  })

  it('shows the empty state before anything is set up', async () => {
    mockApi(
      routes({
        'GET /overview': () =>
          json(200, overview({ plans: { total: 0, enabled: 0 }, repositories: 0, alerts: [], active: [] })),
      }),
    )
    const { wrapper } = await mountView(OverviewView, '/overview')
    expect(wrapper.find('[data-test="overview-empty"]').exists()).toBe(true)
  })
})
