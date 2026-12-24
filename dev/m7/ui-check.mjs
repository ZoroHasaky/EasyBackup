// M7 源文件检查的界面检查（docs/05 §14.8、§14.12）：用无头 Edge 看任务详情的检查卡片、预览和复制路径、只恢复一个文件、
// 预览恢复出来的文件并覆盖源文件、忽略一个文件、概览的提示、运行详情、任务对话框里的检查设置，深色和浅色、手机宽度各截图。
//
// 准备：一个已经有“有发现”的检查结果的任务（本机用 dev/data/m7-seed.sh 造）。
// 用法：EASYBACKUP_URL=http://127.0.0.1:18837 EASYBACKUP_PASS=... PLAN_ID=... node dev/m7/ui-check.mjs
// 通过时退出码是 0。
import { spawn } from 'node:child_process'
import { mkdirSync, mkdtempSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'

const origin = process.env.EASYBACKUP_URL || 'http://127.0.0.1:18837'
const user = process.env.EASYBACKUP_USER || 'admin'
const password = process.env.EASYBACKUP_PASS
const planId = process.env.PLAN_ID
if (!password || !planId) throw new Error('set EASYBACKUP_PASS and PLAN_ID')
const edge = process.env.EDGE || 'C:/Program Files (x86)/Microsoft/Edge/Application/msedge.exe'
const shots = process.env.SHOTS_DIR || 'dev/data/m7-check'
mkdirSync(shots, { recursive: true })
const port = 9357
const sleep = (ms) => new Promise((r) => setTimeout(r, ms))

// ---- 接口 ----
let cookie = ''
async function call(method, path, body) {
  const res = await fetch(`${origin}/api/v1${path}`, {
    method,
    headers: { 'Content-Type': 'application/json', Cookie: cookie },
    body: body === undefined ? undefined : JSON.stringify(body),
  })
  const set = res.headers.get('set-cookie')
  if (set) cookie = set.split(';')[0]
  const text = await res.text()
  if (!res.ok) throw new Error(`${method} ${path}: ${res.status} ${text}`)
  return text ? JSON.parse(text) : undefined
}
async function waitRun(id, ms = 120000) {
  const t0 = Date.now()
  while (Date.now() - t0 < ms) {
    const r = await call('GET', `/runs/${id}`)
    if (!['queued', 'running'].includes(r.status)) return r
    await sleep(500)
  }
  throw new Error('run did not finish')
}

// ---- 浏览器 ----
const profile = mkdtempSync(join(tmpdir(), 'eb-edge-'))
const browser = spawn(
  edge,
  ['--headless=new', `--remote-debugging-port=${port}`, `--user-data-dir=${profile}`, '--no-first-run', 'about:blank'],
  { stdio: 'ignore' },
)
async function cdpTarget() {
  for (let i = 0; i < 50; i++) {
    try {
      const list = await (await fetch(`http://127.0.0.1:${port}/json/list`)).json()
      const page = list.find((t) => t.type === 'page')
      if (page) return page.webSocketDebuggerUrl
    } catch {}
    await sleep(200)
  }
  throw new Error('Edge did not start')
}
const ws = new WebSocket(await cdpTarget())
await new Promise((r) => ws.addEventListener('open', r, { once: true }))
let seq = 0
const pending = new Map()
const consoleLines = new Set()
ws.addEventListener('message', (ev) => {
  const msg = JSON.parse(ev.data)
  if (msg.id && pending.has(msg.id)) {
    pending.get(msg.id)(msg)
    pending.delete(msg.id)
  } else if (msg.method === 'Runtime.consoleAPICalled' && ['error', 'warning'].includes(msg.params.type)) {
    consoleLines.add(msg.params.type + ': ' + msg.params.args.map((a) => a.value ?? a.description).join(' '))
  } else if (msg.method === 'Runtime.exceptionThrown') {
    consoleLines.add('exception: ' + msg.params.exceptionDetails.exception?.description)
  }
})
const send = (method, params = {}) =>
  new Promise((resolve, reject) => {
    const id = ++seq
    pending.set(id, (m) => (m.error ? reject(new Error(`${method}: ${m.error.message}`)) : resolve(m.result)))
    ws.send(JSON.stringify({ id, method, params }))
  })
const evaluate = async (expr) => {
  const r = await send('Runtime.evaluate', { expression: expr, returnByValue: true, awaitPromise: true })
  if (r.exceptionDetails) throw new Error(r.exceptionDetails.exception?.description || r.exceptionDetails.text)
  return r.result.value
}
const waitFor = async (expr, ms = 15000) => {
  const t0 = Date.now()
  while (Date.now() - t0 < ms) {
    if (await evaluate(expr).catch(() => false)) return true
    await sleep(150)
  }
  return false
}
const typeInto = (sel, value) =>
  evaluate(
    `(() => { const el = document.querySelector('${sel} input, ${sel} textarea'); if (!el) return false; el.value = ${JSON.stringify(value)}; el.dispatchEvent(new Event('input', { bubbles: true })); return true })()`,
  )
const click = (sel) =>
  evaluate(`(() => { const el = document.querySelector('${sel}'); if (!el) return false; el.click(); return true })()`)
const clickNth = (sel, i) =>
  evaluate(`(() => { const el = document.querySelectorAll('${sel}')[${i}]; if (!el) return false; el.click(); return true })()`)
const text = (sel) => evaluate(`document.querySelector('${sel}')?.innerText ?? ''`)
const count = (sel) => evaluate(`document.querySelectorAll('${sel}').length`)
const go = (path) => send('Page.navigate', { url: origin + path })
async function shot(name) {
  const { data } = await send('Page.captureScreenshot', { format: 'png', captureBeyondViewport: true })
  writeFileSync(join(shots, `${name}.png`), Buffer.from(data, 'base64'))
}
const dialogButton = (label) =>
  evaluate(
    `(() => { const b = [...document.querySelectorAll('.n-dialog .n-button')].find((x) => x.innerText.includes(${JSON.stringify(label)})); if (!b) return false; b.click(); return true })()`,
  )
const theme = (mode) =>
  evaluate(`localStorage.setItem('easybackup.theme', ${JSON.stringify(mode)}), document.documentElement.dataset.theme = ${JSON.stringify(mode)}, true`)
const noOverflow = () => evaluate('document.documentElement.scrollWidth <= window.innerWidth + 1')

const results = []
function check(name, ok, detail = '') {
  results.push({ name, ok })
  console.log(`${new Date().toISOString().slice(11, 19)} ${ok ? 'ok  ' : 'FAIL'} ${name}${detail ? ` (${detail})` : ''}`)
}

try {
  await send('Page.enable')
  await send('Runtime.enable')
  await send('Emulation.setDeviceMetricsOverride', { width: 1440, height: 900, deviceScaleFactor: 1, mobile: false })
  await call('POST', '/auth/login', { username: user, password })
  const p = await call('GET', `/plans/${planId}`)
  const sum = p.lastScrub?.summary ?? {}
  check('准备：任务最近一次检查有疑似损坏的文件', p.lastScrub?.status === 'warning' && sum.suspectCount >= 2, `${sum.suspectCount}`)

  // 登录
  await go('/login')
  await waitFor(`!!document.querySelector('input[type="password"]')`)
  await evaluate(`(() => { const [u, pw] = document.querySelectorAll('input'); for (const [el, v] of [[u, ${JSON.stringify(user)}], [pw, ${JSON.stringify(password)}]]) { el.value = v; el.dispatchEvent(new Event('input', { bubbles: true })) } return true })()`)
  await evaluate(`[...document.querySelectorAll('button')].find((b) => b.innerText.trim() === '登录').click()`)
  check('登录', await waitFor(`location.pathname !== '/login'`))

  // 概览的提示
  check('概览提示源文件检查有发现', await waitFor(`!!document.querySelector('[data-test="alert-scrub_found-${planId}"]')`))
  const alert = await text(`[data-test="alert-scrub_found-${planId}"]`)
  check('提示里有文件数和任务名', alert.includes(`${sum.suspectCount} 个文件疑似损坏`) && alert.includes(p.name), alert)
  await theme('light')
  await shot('overview-light')

  // 任务详情的检查卡片
  await go(`/plans/${planId}`)
  check('任务详情出现检查卡片', await waitFor(`!!document.querySelector('[data-test="scrub-result"]')`))
  const card = await text('[data-test="scrub-card"]')
  check('卡片里有计划、仓库和下次的时刻', card.includes('每月 1 日 04:00') && card.includes('下次'), card.split('\n').slice(0, 4).join(' | '))
  check('结果标签说明疑似损坏的文件数', (await text('[data-test="scrub-result"]')).includes(`${sum.suspectCount} 个文件疑似损坏`))
  check('逐行列出疑似损坏的文件', (await count('[data-test="suspect"]')) === sum.suspects.length)
  check('说明好版本在哪个快照里', card.includes(sum.baselineId.slice(0, 8)))
  await shot('plan-detail-light')
  await theme('dark')
  await sleep(200)
  await shot('plan-detail-dark')
  await theme('light')

  // 预览第一个文件：源目录里现在的（坏的）和快照里的（好的）都能显示成图片
  await clickNth('[data-test="suspect-preview"]', 0)
  const imgOk = () =>
    waitFor(`(() => { const i = document.querySelector('[data-test="preview-image"]'); return i && i.complete && i.naturalWidth > 0 })()`)
  const brokenShown = () => waitFor(`!!document.querySelector('[data-test="preview-broken"]')`, 5000)
  // 改坏 1 个字节的 JPEG 通常还能解码（只花一块），能显示或者说明显示不出来都行
  check('预览现在的版本', (await imgOk()) || (await brokenShown()))
  await shot('preview-current')
  await click('[data-test="version-baseline"]')
  check('预览快照里的版本', await imgOk())
  await shot('preview-baseline')
  await evaluate(`document.querySelector('.preview-dialog .n-card-header__close')?.click()`)
  await waitFor(`!document.querySelector('[data-test="preview-dialog"]')`)

  // 复制路径：headless 里没有剪贴板权限，退回到 execCommand；提示说明挂载点
  await clickNth('[data-test="suspect-copy"]', 0)
  check('复制路径的提示说明挂载点', await waitFor(`document.body.innerText.includes('/sources/photos 是 docker-compose.yml 里挂载的那个目录') || document.body.innerText.includes('浏览器不允许直接复制')`))

  // 只恢复第一个文件
  await clickNth('[data-test="suspect-restore"]', 0)
  check('恢复前确认', await waitFor(`!!document.querySelector('.n-dialog')`) && (await text('.n-dialog')).includes('把 1 个文件'))
  await dialogButton('恢复')
  check('确认后跳到运行详情', await waitFor(`location.pathname.startsWith('/runs/')`))
  const runId = await evaluate(`location.pathname.split('/').pop()`)
  const r = await waitRun(runId)
  // restic 的 files_restored 把重建的上级目录也算在内，所以看恢复的总字节数：只有这一个文件的大小
  check('恢复成功，只恢复了这一个文件', r.status === 'success' && r.summary.files?.length === 1 &&
    r.summary.restore?.bytes_restored === sum.suspects[0].size, `${r.status} ${r.summary.restore?.bytes_restored} bytes`)
  await waitFor(`document.body.innerText.includes('只恢复了这些文件')`)
  check('运行详情列出恢复的文件', await waitFor(`document.querySelectorAll('[data-test="restored-file"]').length === 1`))
  await shot('restore-run')

  // 预览恢复出来的文件，再覆盖源文件
  await click('[data-test="restored-preview"]')
  check('预览恢复出来的文件', await imgOk())
  await evaluate(`document.querySelector('.preview-dialog .n-card-header__close')?.click()`)
  await waitFor(`!document.querySelector('[data-test="preview-dialog"]')`)
  await click('[data-test="restored-replace"]')
  check('覆盖前确认，说明会留 .replaced', await waitFor(`!!document.querySelector('.n-dialog')`) && (await text('.n-dialog')).includes('.replaced'))
  await dialogButton('覆盖源文件')
  check('确认后跳到覆盖的运行详情', await waitFor(`location.pathname.startsWith('/runs/') && !location.pathname.endsWith('${runId}')`))
  const xid = await evaluate(`location.pathname.split('/').pop()`)
  const x = await waitRun(xid)
  check('覆盖成功，留下了副本', x.status === 'success' && x.summary.files?.[0]?.backup?.endsWith('.replaced'), `${x.status} ${x.error ?? ''}`)
  check('运行详情列出覆盖的结果', await waitFor(`document.querySelectorAll('[data-test="replaced-file"]').length === 1`))
  await shot('replace-run')

  // 忽略第二个文件
  await go(`/plans/${planId}`)
  await waitFor(`document.querySelectorAll('[data-test="suspect-ignore"]').length === ${sum.suspects.length}`)
  await clickNth('[data-test="suspect-ignore"]', 1)
  await waitFor(`!!document.querySelector('.n-dialog')`)
  await dialogButton('忽略')
  check('忽略后列在“已忽略的文件”里', await waitFor(`!!document.querySelector('[data-test="ignored"]')`))
  check('被忽略的那一行没有操作按钮', (await count('[data-test="suspect-ignore"]')) === sum.suspects.length - 1)
  const ignores = await call('GET', `/plans/${planId}/scrub/ignores`)
  check('接口里记下了忽略的文件', ignores.length === 1 && ignores[0].path === sum.suspects[1].path)
  await shot('plan-detail-ignored')

  // 运行详情：检查的汇总
  await go(`/runs/${p.lastScrub.id}`)
  check('检查的运行详情有汇总', await waitFor(`!!document.querySelector('[data-test="scrub-stats"]')`))
  check('汇总里的疑似损坏数', (await text('[data-test="suspect-count"]')) === String(sum.suspectCount))
  await shot('scrub-run')

  // 运行记录筛选
  await go('/runs')
  await waitFor(`document.body.innerText.includes('源文件检查')`)
  check('运行记录的类型筛选有“源文件检查”', await evaluate(`[...document.querySelectorAll('button, .eb-chip, [role="tab"]')].some((b) => b.innerText.trim() === '源文件检查')`))

  // 任务对话框里的检查设置
  await go(`/plans/${planId}`)
  await waitFor(`!!document.querySelector('[data-test="edit"]')`)
  await click('[data-test="edit"]')
  await waitFor(`!!document.querySelector('[data-test="plan-dialog"]')`)
  await click('[data-test="next"]')
  await sleep(150)
  await click('[data-test="next"]')
  check('第 3 步有检查开关并且是开着的', await waitFor(`document.querySelector('[data-test="scrub-enabled"]')?.classList.contains('n-switch--active')`))
  check('检查时间显示每月 1 日', (await text('[data-test="scrub-section"]')).includes('每月几号'))
  await shot('plan-dialog-scrub')
  await theme('dark')
  await sleep(200)
  await shot('plan-dialog-scrub-dark')
  await theme('light')

  // 手机宽度的任务详情
  await send('Emulation.setDeviceMetricsOverride', { width: 390, height: 844, deviceScaleFactor: 2, mobile: true })
  await go(`/plans/${planId}`)
  await waitFor(`!!document.querySelector('[data-test="scrub-card"]')`)
  await sleep(300)
  check('手机宽度没有横向溢出', await noOverflow())
  await shot('plan-detail-mobile')

  check('页面没有报错', consoleLines.size === 0, [...consoleLines].join(' / '))
} finally {
  browser.kill()
}
const failed = results.filter((r) => !r.ok)
console.log(`${results.length - failed.length}/${results.length} passed`)
process.exit(failed.length ? 1 : 0)
