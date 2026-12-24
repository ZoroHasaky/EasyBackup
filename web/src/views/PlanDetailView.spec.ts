import { flushPromises } from '@vue/test-utils'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { json, mockApi, mountView, type Handler } from '@/test/utils'
import PlanDetailView from './PlanDetailView.vue'

const PID = '1a2b3c4d-1111-4c3d-9e2a-1b7d5c4a3f20'
const RID = '9a2b3c4d-1111-4c3d-9e2a-1b7d5c4a3f21'
const RUN = '7c1d2e3f-2222-4c3d-9e2a-1b7d5c4a3f21'
const IGN = '5e1d2e3f-3333-4c3d-9e2a-1b7d5c4a3f21'
const A = '/sources/photos/2024/a.jpg'
const B = '/sources/photos/2024/b.jpg'

const scrubRun = (over: Record<string, unknown> = {}) => ({
  id: RUN,
  kind: 'scrub',
  trigger: 'schedule',
  planId: PID,
  repositoryId: RID,
  status: 'warning',
  queuedAt: '2026-12-01T04:00:00+08:00',
  finishedAt: '2026-12-01T05:10:00+08:00',
  summary: {
    baselineId: 'c'.repeat(64),
    baselineTime: '2026-11-30T02:00:00+08:00',
    suspects: [
      { path: A, size: 2 * 1024 ** 2, mtime: '2024-05-01T10:00:00Z' },
      { path: B, size: 1024, mtime: '2024-05-02T10:00:00Z' },
    ],
    suspectCount: 2,
    changed: 3,
    fileErrors: 1,
    errors: ['/sources/photos/2024/c.jpg: read: input/output error'],
  },
  ...over,
})

const plan = (over: Record<string, unknown> = {}) => ({
  id: PID,
  name: '照片',
  enabled: true,
  sources: ['photos'],
  excludes: [],
  options: {},
  cron: '0 2 * * *',
  retention: { last: 7 },
  targets: [{ repositoryId: RID, repositoryName: 'nas-local' }],
  notify: { channels: [], events: ['warning', 'failed', 'scrub'] },
  scrub: { enabled: true, cron: '0 4 1 * *' },
  scrubRepositoryId: RID,
  nextScrubAt: '2027-01-01T04:00:00+08:00',
  lastScrub: scrubRun(),
  createdAt: '',
  updatedAt: '',
  ...over,
})

function routes(over: Record<string, Handler> = {}): Record<string, Handler> {
  return {
    [`GET /plans/${PID}`]: () => json(200, plan()),
    'GET /repositories': () => json(200, []),
    [`GET /plans/${PID}/snapshots`]: () => json(200, []),
    'GET /runs': () => json(200, []),
    'GET /notify/channels': () => json(200, []),
    'GET /fs': () => json(200, { root: '/sources', path: '', entries: [] }),
    [`GET /plans/${PID}/scrub/ignores`]: () => json(200, []),
    ...over,
  }
}

const $ = (sel: string) => document.querySelector(sel) as HTMLElement | null
const $$ = (sel: string) => [...document.querySelectorAll(sel)] as HTMLElement[]
async function click(sel: string | HTMLElement) {
  ;(typeof sel === 'string' ? $(sel)! : sel).click()
  await flushPromises()
}
// naive-ui 的确认对话框挂在 body 上
const confirm = () => click($$('.n-dialog__action .n-button').at(-1)!)

describe('PlanDetailView · source check', () => {
  afterEach(() => {
    vi.unstubAllGlobals()
    document.body.innerHTML = ''
  })

  it('shows the settings, the latest result and the suspected files', async () => {
    mockApi(routes())
    const { wrapper } = await mountView(PlanDetailView, `/plans/${PID}`)
    const card = wrapper.get('[data-test="scrub-card"]').text()
    expect(card).toContain('每月 1 日 04:00，在 nas-local 上检查')
    expect(card).toContain('下次 2027-01-01 04:00')
    expect(wrapper.get('[data-test="scrub-result"]').text()).toContain('2 个文件疑似损坏，1 个文件读不了')
    expect(card).toContain('和 2026-11-30 02:00 的快照 cccccccc 比较')
    expect(wrapper.findAll('[data-test="suspect"]').map((x) => x.text())).toEqual([
      expect.stringContaining(A),
      expect.stringContaining(B),
    ])
    expect(card).toContain('input/output error')
  })

  it('says when the check is off or has never run', async () => {
    mockApi(
      routes({
        [`GET /plans/${PID}`]: () =>
          json(
            200,
            plan({
              scrub: { enabled: false, cron: '0 4 1 * *' },
              lastScrub: undefined,
              nextScrubAt: undefined,
            }),
          ),
      }),
    )
    const { wrapper } = await mountView(PlanDetailView, `/plans/${PID}`)
    expect(wrapper.find('[data-test="scrub-off"]').exists()).toBe(true)
    expect(wrapper.get('[data-test="scrub-card"]').text()).toContain('还没有检查过')
  })

  it('starts a check and restores one suspected file', async () => {
    const calls = mockApi(
      routes({
        [`POST /plans/${PID}/scrub`]: () => json(202, scrubRun({ status: 'queued', summary: {} })),
        [`POST /plans/${PID}/scrub/restore`]: () =>
          json(202, {
            id: RUN,
            kind: 'restore',
            trigger: 'manual',
            status: 'queued',
            queuedAt: '',
            summary: {},
          }),
      }),
    )
    const { router } = await mountView(PlanDetailView, `/plans/${PID}`)
    await click('[data-test="scrub-now"]')
    expect(calls.some((r) => r.method === 'POST' && r.url.endsWith('/scrub'))).toBe(true)

    // 只恢复一个文件
    await click($$('[data-test="suspect-restore"]')[0]!)
    expect(document.body.textContent).toContain('把 1 个文件从 2026-11-30 02:00 的快照恢复到 /restore')
    await confirm()
    const req = calls.find((r) => r.method === 'POST' && r.url.endsWith('/scrub/restore'))!
    expect(await req.json()).toEqual({ files: [A] })
    await flushPromises()
    expect(router.currentRoute.value.name).toBe('run')
  })

  it('ignores a suspected file', async () => {
    const calls = mockApi(
      routes({
        [`POST /plans/${PID}/scrub/ignores`]: () =>
          json(200, [{ id: IGN, path: B, size: 1024, mtime: '2024-05-02T10:00:00Z', createdAt: '' }]),
      }),
    )
    const { wrapper } = await mountView(PlanDetailView, `/plans/${PID}`)
    // 忽略 b.jpg：它的那一行不再有操作按钮，下面列出已忽略的文件
    await click($$('[data-test="suspect-ignore"]')[1]!)
    await confirm()
    const ig = calls.find((r) => r.method === 'POST' && r.url.endsWith('/scrub/ignores'))!
    expect(await ig.json()).toEqual({ files: [B] })
    expect(wrapper.findAll('[data-test="suspect-ignore"]')).toHaveLength(1)
    expect(wrapper.get('[data-test="ignored"]').text()).toContain(B)
  })
})
