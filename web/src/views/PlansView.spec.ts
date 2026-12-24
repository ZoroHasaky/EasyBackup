import { flushPromises } from '@vue/test-utils'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { useLiveStore } from '@/stores/live'
import { apiError, json, mockApi, mountView, type Handler } from '@/test/utils'
import PlansView from './PlansView.vue'

const PID = '1a2b3c4d-1111-4c3d-9e2a-1b7d5c4a3f20'
const R1 = '9a2b3c4d-1111-4c3d-9e2a-1b7d5c4a3f21'
const R2 = '9a2b3c4d-1111-4c3d-9e2a-1b7d5c4a3f22'

const repo = (id: string, name: string, type = 's3') => ({
  id,
  name,
  storageId: id,
  storageName: name,
  storageType: type,
  path: 'nas',
  url: `s3:http://127.0.0.1:19000/eb-test/${name}`,
  options: {},
  pruneCron: '',
  checkCron: '',
  checkReadPercent: 0,
  createdAt: '',
  updatedAt: '',
})
const plan = (over: Record<string, unknown> = {}) => ({
  id: PID,
  name: '照片',
  enabled: true,
  sources: ['photos'],
  excludes: ['*.tmp'],
  options: {},
  cron: '0 2 * * *',
  retention: { last: 7, daily: 7 },
  targets: [
    { repositoryId: R1, repositoryName: 'oss-main' },
    { repositoryId: R2, repositoryName: 'jianguo' },
  ],
  nextRunAt: '2026-12-16T02:00:00+08:00',
  lastRun: {
    groupId: 'g1',
    status: 'partial',
    queuedAt: '2026-12-15T02:00:00Z',
    finishedAt: '2026-12-15T02:10:00Z',
  },
  createdAt: '',
  updatedAt: '',
  ...over,
})

const CH = '3c1d2e3f-2222-4c3d-9e2a-1b7d5c4a3f21'

function routes(over: Record<string, Handler> = {}): Record<string, Handler> {
  return {
    'GET /plans': () => json(200, [plan()]),
    'GET /repositories': () => json(200, [repo(R1, 'oss-main'), repo(R2, 'jianguo', 'webdav')]),
    'GET /fs': () =>
      json(200, {
        root: '/sources',
        path: '',
        entries: [
          { name: 'photos', path: 'photos', readOnly: true, hasChildren: false },
          { name: 'documents', path: 'documents', readOnly: true, hasChildren: false },
        ],
      }),
    'GET /notify/channels': () =>
      json(200, [
        { id: CH, name: '钉钉群', type: 'dingtalk', enabled: true, summary: '', config: {}, secretSet: [] },
      ]),
    'GET /schedule/preview': () =>
      json(200, {
        timezone: 'Asia/Shanghai',
        next: ['2026-12-16T02:00:00+08:00', '2026-12-17T02:00:00+08:00'],
      }),
    ...over,
  }
}

const $ = (sel: string) => document.querySelector(sel) as HTMLElement | null
async function click(sel: string) {
  $(sel)!.click()
  await flushPromises()
}
async function setInput(sel: string, value: string) {
  const el = document.querySelector(`${sel} input, ${sel} textarea`) as HTMLInputElement
  el.value = value
  el.dispatchEvent(new Event('input', { bubbles: true }))
  await flushPromises()
}

describe('PlansView', () => {
  afterEach(() => {
    vi.unstubAllGlobals()
    document.body.innerHTML = ''
  })

  it('lists plans with targets, schedule and the last result', async () => {
    mockApi(routes())
    const { wrapper } = await mountView(PlansView, '/plans')
    const row = wrapper.get(`[data-test="plan-${PID}"]`)
    expect(row.text()).toContain('照片')
    expect(row.text()).toContain('/sources/photos')
    expect(row.text()).toContain('oss-main')
    expect(row.text()).toContain('jianguo')
    expect(row.text()).toContain('每天 02:00')
    expect(row.text()).toContain('下次 2026-12-16 02:00')
    expect(wrapper.get(`[data-test="last-${PID}"]`).text()).toContain('部分成功')
    expect(wrapper.get(`[data-test="last-${PID}"]`).classes()).toContain('warn')
  })

  it('guides to repositories when there are none', async () => {
    mockApi(routes({ 'GET /plans': () => json(200, []), 'GET /repositories': () => json(200, []) }))
    const { wrapper } = await mountView(PlansView, '/plans')
    expect(wrapper.get('[data-test="plans-empty"]').text()).toContain('先新建一个仓库')
    expect(wrapper.find('[data-test="add-plan"]').exists()).toBe(false)
  })

  it('runs now, and shows stop while running', async () => {
    let running = false
    const calls = mockApi(
      routes({
        'GET /plans': () =>
          json(200, [
            plan(
              running
                ? { lastRun: { groupId: 'g2', status: 'running', queuedAt: '2026-12-15T03:00:00Z' } }
                : {},
            ),
          ]),
        [`POST /plans/${PID}/run`]: () => {
          running = true
          return json(202, { groupId: 'g2', runs: [] })
        },
        [`POST /plans/${PID}/cancel`]: () => new Response(null, { status: 202 }),
      }),
    )
    await mountView(PlansView, '/plans')
    await click(`[data-test="run-${PID}"]`)
    expect(calls.some((r) => r.method === 'POST' && r.url.endsWith(`/plans/${PID}/run`))).toBe(true)
    expect($(`[data-test="stop-${PID}"]`)).not.toBeNull()
    await click(`[data-test="stop-${PID}"]`)
    expect(calls.some((r) => r.url.endsWith(`/plans/${PID}/cancel`))).toBe(true)
  })

  it('reports an overlapping run', async () => {
    mockApi(routes({ [`POST /plans/${PID}/run`]: () => apiError(409, 'plan_running') }))
    await mountView(PlansView, '/plans')
    await click(`[data-test="run-${PID}"]`)
    expect(document.body.textContent).toContain('这个任务已经在排队或运行了')
  })

  it('creates a plan through the four steps', async () => {
    const calls = mockApi(
      routes({
        'GET /plans': () => json(200, []),
        'POST /plans': () => json(201, plan()),
      }),
    )
    await mountView(PlansView, '/plans')
    await click('[data-test="add-plan"]')
    // 第 1 步：名称、目录树、排除规则
    await click('[data-test="next"]')
    expect($('[data-test="error"]')?.textContent).toContain('请填写名称')
    await setInput('[data-test="plan-name"]', '照片')
    const node = [...document.querySelectorAll('[data-test="dir-tree"] .n-tree-node')].find((n) =>
      n.textContent?.includes('photos'),
    ) as HTMLElement
    node.querySelector<HTMLElement>('.n-checkbox')!.click()
    await flushPromises()
    expect($('[data-test="selected-sources"]')?.textContent).toBe('/sources/photos')
    await setInput('[data-test="plan-excludes"]', '*.tmp\n\nnode_modules')
    await click('[data-test="next"]')
    // 第 2 步：没选仓库不能继续；选两个，顺序可以调整
    await click('[data-test="next"]')
    expect($('[data-test="error"]')?.textContent).toContain('至少选一个仓库')
    await click(`[data-test="target-${R2}"] .n-checkbox`)
    await click(`[data-test="target-${R1}"] .n-checkbox`)
    expect($('[data-test="target-order"]')?.textContent).toMatch(/1\s*jianguo.*2\s*oss-main/s)
    await click('[data-test="next"]')
    // 第 3 步：默认每天 02:00，显示接下来的运行时刻；源文件检查默认关闭，打开后默认每月 1 日 04:00，在第一个目标上
    expect($('[data-test="next-runs"]')?.textContent).toContain('2026-12-16 02:00')
    expect($('[data-test="scrub-day"]')).toBeNull()
    await click('[data-test="scrub-enabled"]')
    expect($('[data-test="scrub-day"]')).not.toBeNull()
    expect($('[data-test="scrub-repository"]')?.textContent).toContain('jianguo')
    await click('[data-test="next"]')
    // 第 4 步：选渠道；事件默认是警告和失败，再勾上成功
    expect($('[data-test="event-warning"] .n-checkbox')?.classList).toContain('n-checkbox--checked')
    expect($('[data-test="event-success"] .n-checkbox')?.classList).not.toContain('n-checkbox--checked')
    await click(`[data-test="channel-${CH}"] .n-checkbox`)
    await click('[data-test="event-success"] .n-checkbox')
    await click('[data-test="save"]')
    const body = await calls.find((r) => r.method === 'POST' && r.url.endsWith('/api/v1/plans'))!.json()
    expect(body).toMatchObject({
      name: '照片',
      enabled: true,
      sources: ['photos'],
      excludes: ['*.tmp', 'node_modules'],
      cron: '0 2 * * *',
      retention: { last: 7, hourly: 0, daily: 7, weekly: 4, monthly: 6, yearly: 0 },
      targets: [R2, R1],
      notify: { channels: [CH], events: ['success', 'warning', 'failed', 'scrub'] },
      scrub: { enabled: true, cron: '0 4 1 * *' },
    })
    expect(body.scrub.repositoryId).toBeUndefined()
  })

  it('reloads when a backup run changes', async () => {
    const calls = mockApi(routes())
    const { pinia } = await mountView(PlansView, '/plans')
    const before = calls.filter((r) => r.url.endsWith('/api/v1/plans')).length
    useLiveStore(pinia).emit({
      type: 'run.updated',
      data: { id: 'x', kind: 'backup', trigger: 'manual', status: 'running', queuedAt: '', summary: {} },
    })
    await new Promise((r) => setTimeout(r, 260))
    await flushPromises()
    expect(calls.filter((r) => r.url.endsWith('/api/v1/plans')).length).toBe(before + 1)
  })
})
