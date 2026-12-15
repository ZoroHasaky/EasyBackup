// 渲染图共用的脚本，只用于设计稿：主题、图标、顶栏、管理工作区的左栏。示意数据在 data.js。
// 地址带 ?theme=dark 时用深色，否则用浅色。
document.documentElement.dataset.theme =
  new URLSearchParams(location.search).get('theme') === 'dark' ? 'dark' : 'light'

const ic = (name, cls = '') => {
  if (!EB_ICONS[name]) throw new Error(`icon ${name} is not in web/src/icons/material.ts`)
  return `<svg class="ic ${cls}" viewBox="0 0 24 24" aria-hidden="true">${EB_ICONS[name]}</svg>`
}

// 顶栏（与 web/src/layouts/AppLayout.vue 相同）：标志、名称、实例胶囊，主导航，主题按钮，账号
function topbar(active, { manageAlert = false } = {}) {
  const items = [
    ['dashboard', '概览'],
    ['backup', '备份任务'],
    ['history', '运行记录'],
    ['settings', '管理'],
  ]
  const nav = items
    .map(
      ([i, t]) =>
        `<a class="nav-item${t === active ? ' on' : ''}${t === '管理' && manageAlert ? ' alert' : ''}"><span class="ind">${ic(i, 's18')}</span>${t}</a>`,
    )
    .join('')
  return `<header class="topbar">
    <div class="brand"><img src="../assets/logo.svg" alt="" width="30" height="30">EasyBackup</div>
    <span class="vsep"></span>
    <span class="ipill"><span class="dot success"></span>${INSTANCE}</span>
    <nav class="nav">${nav}<a class="nav-item account">${ic('person', 's18')}admin</a></nav>
    <button class="theme-btn">${ic('brightness_auto', 's18')}</button>
  </header>`
}

// 管理工作区的左栏（与 web/src/components/ManageShell.vue、ManageTabs.vue 相同）
function manageAside(active) {
  const tabs = [
    ['inventory_2', '仓库', REPOS.length],
    ['cloud', '存储', STORAGES.length],
    ['notifications', '通知', 2],
    ['settings', '系统'],
  ]
  return `<aside class="aside">
    <div class="card rail"><div class="label">控制台</div>${tabs
      .map(
        ([i, t, n]) =>
          `<a class="${t === active ? 'on' : ''}">${ic(i, 's18')}${t}${n !== undefined ? `<span class="count">${n}</span>` : ''}</a>`,
      )
      .join('')}</div>
    <div class="card meta">
      <div class="label">实例概况</div>
      <div class="row" style="margin-top:8px;font-weight:600"><span class="dot success"></span>${INSTANCE}</div>
      <div class="meta-rows">
        <div><span>版本</span><b class="mono">1.0.0</b></div>
        <div><span>restic</span><b class="mono">0.20.0</b></div>
        <div><span>rclone</span><b class="mono">1.76.1</b></div>
      </div>
    </div>
  </aside>`
}

const status = {
  success: ['ok', 'success', '成功'],
  warning: ['warn', 'warning', '部分成功'],
  failed: ['bad', 'failed', '失败'],
  running: ['run', 'running', '运行中'],
  queued: ['', '', '排队中'],
}
const spill = (s, text) => {
  const [c, d, label] = status[s]
  return `<span class="spill ${c}"><span class="dot ${d}"></span>${text ?? label}</span>`
}
const repoPill = (id) => {
  const r = REPOS.find((x) => x.id === id)
  return `<span class="pill">${ic(r.icon, 's16')}${r.name}</span>`
}
