import { flushPromises } from '@vue/test-utils'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { apiError, json, mockApi, mountView, type Handler } from '@/test/utils'
import NotificationsView from './NotificationsView.vue'

const CID = '3c1d2e3f-2222-4c3d-9e2a-1b7d5c4a3f21'

const channel = (over: Record<string, unknown> = {}) => ({
  id: CID,
  name: '钉钉群',
  type: 'dingtalk',
  enabled: true,
  summary: 'oapi.dingtalk.com',
  config: {},
  secretSet: ['url', 'signSecret'],
  createdAt: '',
  updatedAt: '',
  ...over,
})

const $ = (sel: string) => document.querySelector(sel) as HTMLElement | null
async function click(sel: string) {
  $(sel)!.click()
  await flushPromises()
}
async function fill(sel: string, value: string) {
  const el = document.querySelector(`${sel} input, ${sel} textarea`) as HTMLInputElement
  el.value = value
  el.dispatchEvent(new Event('input', { bubbles: true }))
  await flushPromises()
}

describe('NotificationsView', () => {
  afterEach(() => {
    vi.unstubAllGlobals()
    document.body.innerHTML = ''
  })

  function routes(over: Record<string, Handler> = {}): Record<string, Handler> {
    return {
      'GET /notify/channels': () => json(200, [channel()]),
      ...over,
    }
  }

  it('lists channels, sends a test and toggles one', async () => {
    const calls = mockApi(
      routes({
        [`POST /notify/channels/${CID}/test`]: () =>
          json(200, { ok: false, message: 'errcode 310000: sign not match', durationMs: 120 }),
        [`PUT /notify/channels/${CID}/enabled`]: () => json(200, channel({ enabled: false })),
      }),
    )
    const { wrapper } = await mountView(NotificationsView, '/notifications')
    const row = wrapper.get(`[data-test="channel-${CID}"]`)
    expect(row.text()).toContain('钉钉群')
    expect(row.text()).toContain('钉钉机器人')
    expect(row.text()).toContain('oapi.dingtalk.com')
    await click(`[data-test="test-${CID}"]`)
    expect(wrapper.get(`[data-test="result-${CID}"]`).text()).toContain('sign not match')
    await click(`[data-test="enabled-${CID}"]`)
    const put = calls.find((r) => r.method === 'PUT')!
    expect(await put.json()).toEqual({ enabled: false })
  })

  it('adds an SMTP channel: picks the type, tests the form, saves', async () => {
    const calls = mockApi(
      routes({
        'GET /notify/channels': () => json(200, []),
        'POST /notify/channels/test': () => json(200, { ok: true, message: '', durationMs: 830 }),
        'POST /notify/channels': () => json(201, channel({ type: 'smtp', name: '邮件' })),
      }),
    )
    await mountView(NotificationsView, '/notifications')
    await click('[data-test="add-channel"]')
    await click('[data-test="type-smtp"]')
    await fill('[data-test="name"]', '邮件')
    await fill('[data-test="host"]', 'smtp.qq.com')
    await fill('[data-test="username"]', 'me@qq.com')
    await fill('[data-test="password"]', 'auth-code')
    await fill('[data-test="from"]', 'EasyBackup <me@qq.com>')
    await fill('[data-test="to"]', 'a@example.com\nb@example.com')
    await click('[data-test="test"]')
    expect($('[data-test="test-result"]')?.textContent).toContain('已发出')
    const testBody = await calls.find((r) => r.url.endsWith('/notify/channels/test'))!.json()
    expect(testBody).toMatchObject({
      name: '邮件',
      type: 'smtp',
      config: {
        host: 'smtp.qq.com',
        security: 'ssl',
        username: 'me@qq.com',
        from: 'EasyBackup <me@qq.com>',
        to: ['a@example.com', 'b@example.com'],
      },
      secret: { password: 'auth-code' },
    })
    await click('[data-test="save"]')
    expect(calls.some((r) => r.method === 'POST' && r.url.endsWith('/notify/channels'))).toBe(true)
  })

  it('edits a channel without resending its secrets and shows field errors', async () => {
    const calls = mockApi(
      routes({
        [`PUT /notify/channels/${CID}`]: () => apiError(400, 'bad_request', { field: 'url' }),
      }),
    )
    await mountView(NotificationsView, '/notifications')
    await click(`[data-test="edit-${CID}"]`)
    // 敏感字段不回显，占位文字说明已设置
    const url = document.querySelector('[data-test="url"] input') as HTMLInputElement
    expect(url.value).toBe('')
    expect(url.placeholder).toContain('已设置')
    await fill('[data-test="name"]', '钉钉群 2')
    await click('[data-test="save"]')
    const body = await calls.find((r) => r.method === 'PUT')!.json()
    expect(body).toEqual({ name: '钉钉群 2', type: 'dingtalk', enabled: true, secret: {} })
    expect($('[data-test="error"]')).not.toBeNull()
  })
})
