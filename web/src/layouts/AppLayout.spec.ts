import { flushPromises } from '@vue/test-utils'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { useSessionStore } from '@/stores/session'
import { useAlertsStore } from '@/stores/alerts'
import { adminUser, json, mockApi, mountView, systemInfo } from '@/test/utils'
import AppLayout from './AppLayout.vue'

afterEach(() => {
  vi.unstubAllGlobals()
  localStorage.clear()
  document.body.innerHTML = ''
})

async function mountShell(path = '/overview') {
  mockApi({ 'GET /overview': () => json(200, { alerts: [] }) })
  const m = await mountView(AppLayout, path)
  const session = useSessionStore(m.pinia)
  session.info = systemInfo({ name: '家里的 NAS' }) as never
  session.user = adminUser as never
  await flushPromises()
  return m
}

describe('AppLayout', () => {
  it('shows the four main entries and the account', async () => {
    const { wrapper } = await mountShell()
    const labels = wrapper.findAll('.nav-item .nav-label').map((a) => a.text())
    expect(labels).toEqual(['概览', '备份任务', '运行记录', '管理', 'admin'])
    expect(wrapper.get('[data-test="nav-overview"]').attributes('aria-current')).toBe('page')
    expect(wrapper.get('[data-test="instance-name"]').text()).toBe('家里的 NAS')
  })

  it('counts the four management pages under “管理”', async () => {
    for (const path of ['/repositories', '/storages', '/notifications', '/system']) {
      const { wrapper } = await mountShell(path)
      expect(wrapper.get('[data-test="nav-repositories"]').classes()).toContain('on')
      expect(wrapper.get('[data-test="nav-overview"]').classes()).not.toContain('on')
      document.body.innerHTML = ''
    }
  })

  it('has short labels for the phone tab bar and hides “管理” there', async () => {
    const { wrapper } = await mountShell()
    expect(wrapper.findAll('.nav-short').map((s) => s.text())).toEqual(['任务', '记录', '我的'])
    expect(wrapper.get('[data-test="nav-repositories"]').classes()).toContain('desktop-only')
  })

  it('puts a dot on “管理” and “我的” when a repository needs attention', async () => {
    const { wrapper, pinia } = await mountShell()
    expect(wrapper.get('[data-test="nav-repositories"]').classes()).not.toContain('alert-desktop')
    useAlertsStore(pinia).alerts = [{ kind: 'kit_missing', id: adminUser.id, name: 'oss' }]
    await flushPromises()
    expect(wrapper.get('[data-test="nav-repositories"]').classes()).toContain('alert-desktop')
    expect(wrapper.get('[data-test="nav-account"]').classes()).toContain('alert-phone')
    // 任务失败的提示只在概览页上，不点亮“管理”
    useAlertsStore(pinia).alerts = [{ kind: 'plan_failed', id: adminUser.id, name: 'p' }]
    await flushPromises()
    expect(wrapper.get('[data-test="nav-repositories"]').classes()).not.toContain('alert-desktop')
  })

  it('cycles through the three appearances', async () => {
    const { wrapper } = await mountShell()
    const btn = wrapper.get('.theme-btn')
    const seen: string[] = []
    for (let i = 0; i < 3; i++) {
      await btn.trigger('click')
      seen.push(document.documentElement.dataset.theme ?? '')
    }
    // 跟随系统 → 浅色 → 深色 → 跟随系统（jsdom 里系统是浅色）
    expect(seen).toEqual(['light', 'dark', 'light'])
  })
})
