import { flushPromises } from '@vue/test-utils'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { apiError, json, mockApi, mountView, type Handler } from '@/test/utils'
import PlanDetailView from './PlanDetailView.vue'
import RunDetailView from './RunDetailView.vue'

// 源文件检查报告的文件、恢复出来的文件：预览、复制路径、覆盖源文件（docs/05 §14.12）
const PID = '1a2b3c4d-1111-4c3d-9e2a-1b7d5c4a3f20'
const RID = '9a2b3c4d-1111-4c3d-9e2a-1b7d5c4a3f21'
const SCRUB = '7c1d2e3f-2222-4c3d-9e2a-1b7d5c4a3f21'
const RESTORE = '6c1d2e3f-4444-4c3d-9e2a-1b7d5c4a3f21'
const REPLACE = '5c1d2e3f-5555-4c3d-9e2a-1b7d5c4a3f21'
const A = '/sources/photos/2024/a.jpg'
const C = '/sources/photos/2024/c.cr2'
const TARGET = '/restore/照片-20261130-020000-cccccccc'

const plan = () => ({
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
  lastScrub: {
    id: SCRUB,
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
      suspects: [{ path: A, size: 1024, mtime: '2024-05-01T10:00:00Z' }],
      suspectCount: 1,
      changed: 0,
      fileErrors: 1,
      errors: [`${C}: read: input/output error`],
      unreadable: [{ path: C, size: 0, mtime: '0001-01-01T00:00:00Z' }],
    },
  },
  createdAt: '',
  updatedAt: '',
})

const restoreRun = (over: Record<string, unknown> = {}) => ({
  id: RESTORE,
  kind: 'restore',
  trigger: 'manual',
  planId: PID,
  repositoryId: RID,
  status: 'success',
  queuedAt: '2026-12-01T06:00:00+08:00',
  finishedAt: '2026-12-01T06:00:05+08:00',
  summary: {
    target: TARGET,
    mode: 'new',
    snapshotId: 'c'.repeat(64),
    files: [A, C],
    restore: { files_restored: 2, files_skipped: 0, bytes_restored: 2048, total_bytes: 2048 },
  },
  ...over,
})

function routes(over: Record<string, Handler> = {}): Record<string, Handler> {
  return {
    [`GET /plans/${PID}`]: () => json(200, plan()),
    'GET /plans': () => json(200, [plan()]),
    'GET /repositories': () => json(200, []),
    [`GET /plans/${PID}/snapshots`]: () => json(200, []),
    'GET /runs': () => json(200, []),
    'GET /notify/channels': () => json(200, []),
    'GET /fs': () => json(200, { root: '/sources', path: '', entries: [] }),
    [`GET /plans/${PID}/scrub/ignores`]: () => json(200, []),
    [`GET /runs/${RESTORE}`]: () => json(200, restoreRun()),
    [`GET /runs/${RESTORE}/log`]: () => new Response('', { headers: { 'X-Log-Size': '0' } }),
    ...over,
  }
}

const $ = (sel: string) => document.querySelector(sel) as HTMLElement | null
const $$ = (sel: string) => [...document.querySelectorAll(sel)] as HTMLElement[]
async function click(sel: string | HTMLElement) {
  ;(typeof sel === 'string' ? $(sel)! : sel).click()
  await flushPromises()
}
const confirm = () => click($$('.n-dialog__action .n-button').at(-1)!)

describe('suspected files · preview, copy, replace', () => {
  afterEach(() => {
    vi.unstubAllGlobals()
    document.body.innerHTML = ''
  })

  it('previews both versions of a suspected file and copies its path', async () => {
    vi.stubGlobal('URL', Object.assign(URL, { createObjectURL: () => 'blob:x', revokeObjectURL: () => {} }))
    const calls = mockApi(
      routes({
        [`GET /plans/${PID}/scrub/file`]: (req) =>
          new URL(req.url).searchParams.get('version') === 'baseline'
            ? new Response('good', { headers: { 'Content-Type': 'image/jpeg' } })
            : new Response('bad', { headers: { 'Content-Type': 'image/jpeg' } }),
      }),
    )
    const writeText = vi.fn(async () => {})
    vi.stubGlobal('navigator', { ...navigator, clipboard: { writeText } })
    await mountView(PlanDetailView, `/plans/${PID}`)

    await click('[data-test="suspect-preview"]')
    const files = () =>
      calls.filter((r) => r.url.includes('/scrub/file')).map((r) => new URL(r.url).searchParams)
    expect(files()[0]!.get('path')).toBe(A)
    expect(files()[0]!.get('version')).toBe('current')
    expect($('[data-test="preview-image"]')).not.toBeNull()
    await click('[data-test="version-baseline"]')
    expect(files().at(-1)!.get('version')).toBe('baseline')

    await click('[data-test="suspect-copy"]')
    expect(writeText).toHaveBeenCalledWith(A)
    expect(document.body.textContent).toContain('/sources/photos 是 docker-compose.yml 里挂载的那个目录')
  })

  it('lists unreadable files with preview of the snapshot version and restore', async () => {
    const calls = mockApi(
      routes({
        [`POST /plans/${PID}/scrub/restore`]: () => json(202, restoreRun({ status: 'queued' })),
        [`GET /plans/${PID}/scrub/file`]: () => apiError(422, 'file_unreadable'),
      }),
    )
    await mountView(PlanDetailView, `/plans/${PID}`)
    const row = $('[data-test="unreadable"]')!
    expect(row.textContent).toContain(C)
    expect(row.textContent).toContain('input/output error')

    // 浏览器不能显示 CR2：只给下载，不去取文件
    await click('[data-test="unreadable-preview"]')
    expect($('[data-test="preview-unsupported"]')).not.toBeNull()
    expect(calls.some((r) => r.url.includes('/scrub/file'))).toBe(false)
    await click($$('.n-card-header__close')[0] ?? $('[data-test="preview-download"]')!)

    await click('[data-test="unreadable-restore"]')
    await confirm()
    const req = calls.find((r) => r.method === 'POST' && r.url.endsWith('/scrub/restore'))!
    expect(await req.json()).toEqual({ files: [C] })
  })

  it('restore-all includes the unreadable files', async () => {
    const calls = mockApi(
      routes({ [`POST /plans/${PID}/scrub/restore`]: () => json(202, restoreRun({ status: 'queued' })) }),
    )
    await mountView(PlanDetailView, `/plans/${PID}`)
    await click('[data-test="restore-suspects"]')
    expect(document.body.textContent).toContain('把 2 个文件')
    await confirm()
    const req = calls.find((r) => r.method === 'POST' && r.url.endsWith('/scrub/restore'))!
    expect(await req.json()).toEqual({})
  })

  it('shows a preview error when the file cannot be read', async () => {
    mockApi(routes({ [`GET /plans/${PID}/scrub/file`]: () => apiError(422, 'file_unreadable') }))
    await mountView(PlanDetailView, `/plans/${PID}`)
    await click('[data-test="suspect-preview"]')
    expect($('[data-test="preview-error"]')!.textContent).toContain('文件读不了')
  })

  it('lists restored files and replaces one source file', async () => {
    const calls = mockApi(
      routes({
        [`POST /runs/${RESTORE}/replace`]: () => json(202, restoreRun({ id: REPLACE, status: 'queued' })),
      }),
    )
    const { router } = await mountView(RunDetailView, `/runs/${RESTORE}`)
    const rows = $$('[data-test="restored-file"]')
    expect(rows.map((r) => r.querySelector('.path')!.textContent)).toEqual([`${TARGET}${A}`, `${TARGET}${C}`])
    expect(rows[0]!.textContent).toContain(`快照里的 ${A}`)

    await click($$('[data-test="restored-replace"]')[0]!)
    expect(document.body.textContent).toContain('.replaced')
    await confirm()
    const req = calls.find((r) => r.method === 'POST' && r.url.endsWith('/replace'))!
    expect(await req.json()).toEqual({ files: [A] })
    await flushPromises()
    expect(router.currentRoute.value.params.id).toBe(REPLACE)
  })

  it('explains read-only sources when replacing', async () => {
    mockApi(routes({ [`POST /runs/${RESTORE}/replace`]: () => apiError(409, 'sources_read_only') }))
    await mountView(RunDetailView, `/runs/${RESTORE}`)
    await click('[data-test="replace-all"]')
    await confirm()
    expect(document.body.textContent).toContain('只读挂载的（compose 里的 :ro）')
  })

  it('shows the result of a replace run', async () => {
    mockApi(
      routes({
        [`GET /runs/${REPLACE}`]: () =>
          json(
            200,
            restoreRun({
              id: REPLACE,
              summary: {
                mode: 'replace',
                restoreRunId: RESTORE,
                target: TARGET,
                files: [
                  { path: A, backup: `${TARGET}${A}.replaced` },
                  { path: C, error: 'the source file was modified after the source check' },
                ],
              },
            }),
          ),
        [`GET /runs/${REPLACE}/log`]: () => new Response('', { headers: { 'X-Log-Size': '0' } }),
      }),
    )
    const { wrapper } = await mountView(RunDetailView, `/runs/${REPLACE}`)
    expect(wrapper.find('[data-test="restore-stats"]').exists()).toBe(false)
    expect(wrapper.find('[data-test="restored-files"]').exists()).toBe(false)
    const rows = wrapper.findAll('[data-test="replaced-file"]').map((r) => r.text())
    expect(rows[0]).toContain(`${TARGET}${A}.replaced`)
    expect(rows[1]).toContain('modified after the source check')
  })
})
