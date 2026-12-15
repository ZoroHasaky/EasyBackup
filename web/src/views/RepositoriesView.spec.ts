import { flushPromises } from '@vue/test-utils'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { useLiveStore } from '@/stores/live'
import { apiError, json, mockApi, mountView, type Handler } from '@/test/utils'
import RepositoriesView from './RepositoriesView.vue'

const SID = '6f1c2a5e-8f0b-4c3d-9e2a-1b7d5c4a3f20'
const RID = '9a2b3c4d-1111-4c3d-9e2a-1b7d5c4a3f20'
const RUN = '7c1d2e3f-2222-4c3d-9e2a-1b7d5c4a3f20'

const storage = {
  id: SID,
  name: '测试端点',
  type: 's3',
  summary: '127.0.0.1:19000 / eb-test',
  basePath: '',
  proxy: '',
  tpsLimit: 0,
  secretSet: true,
  repositories: 0,
  createdAt: '',
  updatedAt: '',
}
const repo = (over: Record<string, unknown> = {}) => ({
  id: RID,
  name: 'oss-main',
  storageId: SID,
  storageName: '测试端点',
  storageType: 's3',
  path: 'nas',
  url: 's3:http://127.0.0.1:19000/eb-test/nas',
  options: {},
  pruneCron: '0 3 * * 0',
  checkCron: '0 3 * * 6',
  checkReadPercent: 0,
  stats: { totalSize: 3 * 1024 ** 3, totalUncompressedSize: 0, snapshotsCount: 12 },
  createdAt: '2026-12-15T00:00:00Z',
  updatedAt: '2026-12-15T00:00:00Z',
  ...over,
})
const run = (status: string, summary: Record<string, unknown> = {}) => ({
  id: RUN,
  kind: 'selftest',
  trigger: 'manual',
  repositoryId: RID,
  status,
  queuedAt: '2026-12-15T02:00:00Z',
  finishedAt: status === 'running' ? undefined : '2026-12-15T02:00:10Z',
  summary,
})

function routes(over: Record<string, Handler> = {}): Record<string, Handler> {
  return {
    'GET /repositories': () => json(200, [repo()]),
    'GET /storages': () => json(200, [storage]),
    'GET /runs': () => json(200, []),
    'GET /repositories/password': () => json(200, { password: 'Gen3ratedPassw0rdGen3ratedPassw0' }),
    ...over,
  }
}

const $ = (sel: string) => document.querySelector(sel) as HTMLElement | null
async function setInput(sel: string, value: string) {
  const el = document.querySelector(`${sel} input`) as HTMLInputElement
  el.value = value
  el.dispatchEvent(new Event('input', { bubbles: true }))
  await flushPromises()
}
async function click(sel: string) {
  $(sel)!.click()
  await flushPromises()
}

describe('RepositoriesView', () => {
  afterEach(() => {
    vi.unstubAllGlobals()
    document.body.innerHTML = ''
  })

  it('lists repositories and reminds about the recovery kit', async () => {
    mockApi(routes())
    const { wrapper } = await mountView(RepositoriesView, '/repositories')
    const row = wrapper.get(`[data-test="repository-${RID}"]`)
    expect(row.text()).toContain('oss-main')
    expect(row.text()).toContain('3.0 GB')
    expect(row.text()).toContain('12 个快照')
    expect(row.text()).toContain('还没有自检过')
    expect(wrapper.find(`[data-test="kit-reminder-${RID}"]`).exists()).toBe(true)
    expect(row.find('.kit-btn.alert').exists()).toBe(true)
  })

  it('creates a repository, follows the selftest and asks to download the kit', async () => {
    const calls = mockApi(
      routes({
        'GET /repositories': () => json(200, []),
        'POST /repositories/probe': () =>
          json(200, { state: 'empty', url: 's3:http://127.0.0.1:19000/eb-test/nas', defaults: {} }),
        'POST /repositories': () => json(201, { repository: repo(), created: true, selftestRunId: RUN }),
        [`GET /runs/${RUN}`]: () => json(200, run('running')),
      }),
    )
    const { wrapper, pinia } = await mountView(RepositoriesView, '/repositories')
    await wrapper.get('[data-test="add-repository"]').trigger('click')
    await flushPromises()
    await setInput('[data-test="repo-name"]', 'oss-main')
    await setInput('[data-test="repo-path"]', 'nas')
    await click('[data-test="next"]')
    // 密码是系统生成的；明确提示丢失后无法恢复
    expect(($('[data-test="repo-password"] input') as HTMLInputElement).value).toBe(
      'Gen3ratedPassw0rdGen3ratedPassw0',
    )
    expect($('[data-test="password-warning"]')?.textContent).toContain('密码丢失后数据无法恢复')
    await click('[data-test="next"]')
    expect($('[data-test="probe-empty"]')).not.toBeNull()
    await click('[data-test="create"]')
    const create = calls.find((r) => r.method === 'POST' && r.url.endsWith('/api/v1/repositories'))
    expect(await create?.json()).toEqual({
      name: 'oss-main',
      storageId: SID,
      path: 'nas',
      password: 'Gen3ratedPassw0rdGen3ratedPassw0',
      selftest: true,
    })
    expect($('[data-test="created"]')?.textContent).toContain('已初始化')

    // 自检的进展从实时推送里来
    const live = useLiveStore(pinia)
    live.emit({ type: 'run.progress', data: { id: RUN, step: 'restore' } })
    live.emit({
      type: 'run.updated',
      data: run('success', {
        steps: [
          { name: 'backup', ok: true },
          { name: 'restore', ok: true },
          { name: 'forget', ok: true },
        ],
      }) as never,
    })
    await flushPromises()
    expect($('[data-test="selftest"]')?.textContent).toContain('自检通过')

    // 没有下载恢复凭据就关闭，再提醒一次
    await click('[data-test="to-kit"]')
    expect($('[data-test="kit-password"]')).not.toBeNull()
    await click('[data-test="done"]')
    expect(document.body.textContent).toContain('还没有下载恢复凭据')
  })

  it('stops at a wrong password for an existing repository', async () => {
    mockApi(
      routes({
        'GET /repositories': () => json(200, []),
        'POST /repositories/probe': () =>
          json(200, { state: 'wrong_password', url: 'x', defaults: {}, message: 'Fatal: wrong password' }),
      }),
    )
    const { wrapper } = await mountView(RepositoriesView, '/repositories')
    await wrapper.get('[data-test="add-repository"]').trigger('click')
    await flushPromises()
    await setInput('[data-test="repo-name"]', 'r')
    await setInput('[data-test="repo-path"]', 'p')
    await click('[data-test="next"]')
    await click('[data-test="next"]')
    expect($('[data-test="probe-wrong-password"]')).not.toBeNull()
    expect(($('[data-test="create"]') as HTMLButtonElement).disabled).toBe(true)
  })

  it('downloads the recovery kit after re-entering the admin password', async () => {
    const created: string[] = []
    const createURL = vi.spyOn(URL, 'createObjectURL').mockReturnValue('blob:kit')
    const revokeURL = vi.spyOn(URL, 'revokeObjectURL').mockImplementation(() => undefined)
    const clickSpy = vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(function (
      this: HTMLAnchorElement,
    ) {
      created.push(this.download)
    })
    const calls = mockApi(
      routes({
        [`POST /repositories/${RID}/recovery-kit`]: async (req) => {
          const body = (await req.json()) as { password: string }
          if (body.password !== 'kitchen-window-42') return apiError(400, 'wrong_password')
          return new Response('EasyBackup 恢复凭据\n仓库密码：xyz', {
            headers: {
              'Content-Type': 'text/plain',
              'Content-Disposition': 'attachment; filename="easybackup-recovery-oss-main.txt"',
            },
          })
        },
      }),
    )
    const { wrapper } = await mountView(RepositoriesView, '/repositories')
    await wrapper.get(`[data-test="kit-${RID}"]`).trigger('click')
    await flushPromises()
    await setInput('[data-test="kit-password"]', 'wrong-one-1')
    await click('[data-test="kit-download"]')
    expect($('[data-test="kit-error"]')?.textContent).toContain('当前密码不对')
    await setInput('[data-test="kit-password"]', 'kitchen-window-42')
    await click('[data-test="kit-download"]')
    expect(created).toEqual(['easybackup-recovery-oss-main.txt'])
    expect($('[data-test="kit-done"]')).not.toBeNull()
    expect(calls.filter((r) => r.url.endsWith('/recovery-kit'))).toHaveLength(2)
    clickSpy.mockRestore()
    createURL.mockRestore()
    revokeURL.mockRestore()
  })
})
