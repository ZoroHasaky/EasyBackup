// M0 的界面检查（docs/05 §3、§11）：用无头 Edge 在页面上走一遍 M0 的验收步骤。
//   初始化向导（输入初始化码、创建管理员）→ 空的概览 → 三种外观 → 深色下刷新不闪浅色 → 退出 → 重新登录。
// 截图保存到 dev/data/m0-check/，最后打印页面上出现过的报错。
//
// 用法（实例必须是还没有初始化的）：
//   EASYBACKUP_URL=http://192.168.10.78:18810 SETUP_CODE=ABCD-2345 node dev/m0/ui-check.mjs
// 通过时退出码是 0，任何一步失败时打印原因并以 1 退出。
import { spawn } from 'node:child_process'
import { mkdirSync, mkdtempSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'

const origin = process.env.EASYBACKUP_URL || 'http://127.0.0.1:18810'
const setupCode = process.env.SETUP_CODE
if (!setupCode) throw new Error('set SETUP_CODE (docker exec <容器> easybackup setup-code)')
const password = process.env.EASYBACKUP_PASS || 'kitchen-window-42'
const edge = process.env.EDGE || 'C:/Program Files (x86)/Microsoft/Edge/Application/msedge.exe'
const shots = process.env.SHOTS_DIR || 'dev/data/m0-check'
mkdirSync(shots, { recursive: true })
const port = 9351
const sleep = (ms) => new Promise((r) => setTimeout(r, ms))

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
// 页面第一次绘制时的主题：Page.frameNavigated 之后、样式加载之前 theme-init.js 已经写好 data-theme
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
const waitFor = async (expr, ms = 10000) => {
  const t0 = Date.now()
  while (Date.now() - t0 < ms) {
    if (await evaluate(expr).catch(() => false)) return true
    await sleep(100)
  }
  return false
}
// 初始化向导的三步表单都在页面上（v-show），只操作当前可见的那个
const visible = (sel) =>
  `[...document.querySelectorAll('${sel}')].find((el) => el.closest('form')?.style.display !== 'none' && el.offsetParent !== null)`
const typeInto = (sel, value) =>
  evaluate(
    `(() => { const el = document.querySelector('${sel} input'); el.value = ${JSON.stringify(value)}; el.dispatchEvent(new Event('input', { bubbles: true })); return true })()`,
  )
const click = (sel) => evaluate(`(() => { const el = ${visible(sel)}; if (!el) return false; el.click(); return true })()`)
const go = (path) => send('Page.navigate', { url: origin + path })
async function shot(name) {
  const { data } = await send('Page.captureScreenshot', { format: 'png' })
  writeFileSync(join(shots, `${name}.png`), Buffer.from(data, 'base64'))
}

const results = []
function check(name, ok, detail = '') {
  results.push({ name, ok })
  console.log(`${ok ? 'ok  ' : 'FAIL'} ${name}${detail ? ` (${detail})` : ''}`)
}

try {
  await send('Page.enable')
  await send('Runtime.enable')
  await send('Emulation.setDeviceMetricsOverride', { width: 1440, height: 900, deviceScaleFactor: 1, mobile: false })

  // 1. 打开页面：尚未初始化，进初始化向导
  await go('/')
  check('redirected to /setup', await waitFor(`location.pathname === '/setup' && !!document.querySelector('[data-test="code"]')`))
  await shot('01-setup-code')

  // 2. 初始化码
  await typeInto('[data-test="code"]', setupCode)
  await click('[data-test="next"]')
  check('setup code accepted', await waitFor(`!!(${visible('[data-test="username"]')})`))

  // 3. 管理员
  await typeInto('[data-test="username"]', 'admin')
  await typeInto('[data-test="password"]', password)
  await typeInto('[data-test="confirm"]', password)
  await click('[data-test="next"]')
  check('instance step shown', await waitFor(`!!(${visible('[data-test="instance-name"]')})`))
  const sources = await evaluate(`document.querySelector('[data-test="sources"]')?.innerText ?? ''`)
  check('source dirs listed read-only', /photos/.test(sources) && /只读/.test(sources), sources.replace(/\s+/g, ' '))
  check('restore dir writable', await evaluate(`/可写/.test(document.querySelector('[data-test="restore"]')?.innerText ?? '')`))
  await shot('02-setup-instance')

  // 4. 完成：自动登录，进入空的概览
  await typeInto('[data-test="instance-name"]', 'M0 验收')
  await click('[data-test="submit"]')
  check('empty overview after setup', await waitFor(`location.pathname === '/overview' && !!document.querySelector('[data-test="overview-empty"]')`))
  check('instance name in top bar', await waitFor(`document.querySelector('[data-test="instance-name"]')?.innerText === 'M0 验收'`))
  await sleep(300)
  await shot('03-overview-light')

  // 5. 三种外观：顶栏按钮按 跟随系统 → 浅色 → 深色 → 跟随系统 切换
  await send('Emulation.setEmulatedMedia', { features: [{ name: 'prefers-color-scheme', value: 'light' }] })
  const seen = []
  for (let i = 0; i < 3; i++) {
    await click('.theme-btn')
    await sleep(100)
    seen.push(await evaluate(`document.documentElement.dataset.theme + '/' + (localStorage.getItem('easybackup.theme') ?? 'system')`))
  }
  check('theme button cycles light, dark, system', seen.join(',') === 'light/light,dark/dark,light/system', seen.join(','))
  await send('Emulation.setEmulatedMedia', { features: [{ name: 'prefers-color-scheme', value: 'dark' }] })
  await sleep(100)
  check('system mode follows the OS', (await evaluate(`document.documentElement.dataset.theme`)) === 'dark')

  // 6. 深色下刷新不闪浅色：主文档的脚本执行之前就写好 data-theme（theme-init.js 在样式之前同步执行）
  await send('Emulation.setEmulatedMedia', { features: [{ name: 'prefers-color-scheme', value: 'light' }] })
  await evaluate(`localStorage.setItem('easybackup.theme', 'dark')`)
  const { identifier } = await send('Page.addScriptToEvaluateOnNewDocument', {
    // 在 index.html 的任何脚本之前运行：记下 <head> 解析到 theme-init.js 之后、第一个样式表生效之前的主题
    source: `new MutationObserver((_, o) => { const s = document.querySelector('link[rel=stylesheet],style'); if (s && !window.__firstStyleTheme) { window.__firstStyleTheme = document.documentElement.dataset.theme || 'none'; o.disconnect() } }).observe(document, { childList: true, subtree: true })`,
  })
  await send('Page.reload')
  await waitFor(`!!document.querySelector('[data-test="overview-empty"]')`)
  const first = await evaluate(`window.__firstStyleTheme`)
  check('dark before the first stylesheet on reload', first === 'dark', `data-theme was ${first}`)
  await send('Page.removeScriptToEvaluateOnNewDocument', { identifier })
  await sleep(300)
  await shot('04-overview-dark')

  // 7. 管理和“我的”两个页面能打开
  await go('/repositories')
  check('manage shell renders', await waitFor(`!!document.querySelector('.manage-frame') && !!document.querySelector('[data-test="placeholder"]')`))
  await shot('05-manage-dark')
  await go('/account')
  check('account page renders', await waitFor(`!!document.querySelector('[data-test="account-page"]')`))

  // 8. 退出，再用用户名和密码登录
  await click('[data-test="logout"]')
  check('logout goes to login', await waitFor(`location.pathname === '/login'`))
  await evaluate(`localStorage.removeItem('easybackup.theme')`)
  await go('/login')
  await waitFor(`!!document.querySelector('[data-test="username"]')`)
  await typeInto('[data-test="username"]', 'admin')
  await typeInto('[data-test="password"]', password)
  await click('[data-test="submit"]')
  check('login with the new admin', await waitFor(`location.pathname === '/overview'`))
  await shot('06-overview-after-login')
} catch (e) {
  check('script', false, e.message)
} finally {
  if (consoleLines.size) console.log('console:\n  ' + [...consoleLines].join('\n  '))
  ws.close()
  browser.kill()
}
const failed = results.filter((r) => !r.ok).length
console.log(failed ? `${failed} check(s) failed` : 'all ui checks passed')
process.exit(failed ? 1 : 0)
