// M1 的界面检查（docs/05 §4、§11）：用无头 Edge 在页面上走一遍 M1 的验收步骤。
//   登录 → 管理 · 存储：填错密码、地址、桶时显示具体原因；添加 S3 和 WebDAV 两个存储（指向测试端点）
//   → 管理 · 仓库：各新建一个仓库，自检通过 → 下载恢复凭据（输入管理员密码）。
// 恢复凭据保存到 SHOTS_DIR，供之后用原版 restic 打开仓库（docs/05 §4 验收）。
//
// 用法（实例已经初始化，带 deploy/test/compose.yaml 的测试端点）：
//   EASYBACKUP_URL=http://192.168.10.78:18810 EASYBACKUP_PASS=... node dev/m1/ui-check.mjs
// 通过时退出码是 0。
import { spawn } from 'node:child_process'
import { mkdirSync, mkdtempSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'

const origin = process.env.EASYBACKUP_URL || 'http://127.0.0.1:18810'
const user = process.env.EASYBACKUP_USER || 'admin'
const password = process.env.EASYBACKUP_PASS
if (!password) throw new Error('set EASYBACKUP_PASS')
// 测试端点在容器网络里的地址（deploy/test/compose.yaml）；本机跑时用 127.0.0.1:19000 / 19001
const S3 = process.env.TEST_S3 || 'http://eb-s3:9000'
const DAV = process.env.TEST_DAV || 'http://eb-dav:8080'
const edge = process.env.EDGE || 'C:/Program Files (x86)/Microsoft/Edge/Application/msedge.exe'
const shots = process.env.SHOTS_DIR || 'dev/data/m1-check'
mkdirSync(shots, { recursive: true })
const port = 9352
const sleep = (ms) => new Promise((r) => setTimeout(r, ms))
const suffix = Date.now().toString(36)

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
// Naive UI 的输入框和文本框：设置值并触发 input 事件
const typeInto = (sel, value) =>
  evaluate(
    `(() => { const el = document.querySelector('${sel} input, ${sel} textarea'); if (!el) return false; el.value = ${JSON.stringify(value)}; el.dispatchEvent(new Event('input', { bubbles: true })); return true })()`,
  )
const click = (sel) =>
  evaluate(`(() => { const el = document.querySelector('${sel}'); if (!el) return false; el.click(); return true })()`)
const text = (sel) => evaluate(`document.querySelector('${sel}')?.innerText ?? ''`)
const go = (path) => send('Page.navigate', { url: origin + path })
async function shot(name) {
  const { data } = await send('Page.captureScreenshot', { format: 'png' })
  writeFileSync(join(shots, `${name}.png`), Buffer.from(data, 'base64'))
}
// 下拉框（NSelect）：点开后选文字包含 label 的一项
async function selectOption(sel, label) {
  await click(`${sel} .n-base-selection`)
  await waitFor(`!!document.querySelector('.n-base-select-option')`)
  return evaluate(
    `(() => { const o = [...document.querySelectorAll('.n-base-select-option')].find((x) => x.innerText.includes(${JSON.stringify(label)})); if (!o) return false; o.click(); return true })()`,
  )
}
// 确认对话框里点文字是 label 的按钮
const dialogButton = (label) =>
  evaluate(
    `(() => { const b = [...document.querySelectorAll('.n-dialog .n-button')].find((x) => x.innerText.includes(${JSON.stringify(label)})); if (!b) return false; b.click(); return true })()`,
  )

const results = []
function check(name, ok, detail = '') {
  results.push({ name, ok })
  console.log(`${ok ? 'ok  ' : 'FAIL'} ${name}${detail ? ` (${detail})` : ''}`)
}

// 在添加存储的对话框里按类型填表；fields 是 data-test -> 值
async function fillStorage(type, fields) {
  await go('/storages')
  await waitFor(`!!document.querySelector('[data-test="add-storage"]')`)
  await click('[data-test="add-storage"]')
  await waitFor(`!!document.querySelector('[data-test="type-${type}"]')`)
  await click(`[data-test="type-${type}"]`)
  await waitFor(`!!document.querySelector('[data-test="name"]')`)
  for (const [k, v] of Object.entries(fields)) {
    if (k === 'preset') await selectOption('[data-test="preset"]', v)
    else await typeInto(`[data-test="${k}"]`, v)
  }
}
async function testResult() {
  await click('[data-test="test"]')
  await waitFor(`!!document.querySelector('[data-test="test-result"], [data-test="storage-dialog"] [data-test="error"]')`, 40000)
  return text('[data-test="test-result"]')
}

const s3Fields = (over = {}) => ({
  preset: 'MinIO',
  name: `s3-${suffix}`,
  endpoint: S3,
  bucket: 'eb-test',
  'access-key': 'eb-test-key',
  'secret-key': 'eb-test-secret-123',
  ...over,
})
const davFields = (over = {}) => ({ name: `dav-${suffix}`, url: DAV, user: 'eb-dav', password: 'eb-dav-pass-123', ...over })

try {
  await send('Page.enable')
  await send('Runtime.enable')
  await send('Emulation.setDeviceMetricsOverride', { width: 1440, height: 900, deviceScaleFactor: 1, mobile: false })
  // 下载的恢复凭据保存到 shots 目录
  await send('Browser.setDownloadBehavior', { behavior: 'allow', downloadPath: join(process.cwd(), shots) }).catch(() =>
    send('Page.setDownloadBehavior', { behavior: 'allow', downloadPath: join(process.cwd(), shots) }),
  )

  // 1. 登录
  await go('/login')
  await waitFor(`!!document.querySelector('[data-test="username"]')`)
  await typeInto('[data-test="username"]', user)
  await typeInto('[data-test="password"]', password)
  await click('[data-test="submit"]')
  check('login', await waitFor(`location.pathname === '/overview'`))
  check('live events connected', await waitFor(`document.querySelector('.instance-pill .eb-dot')?.classList.contains('success')`, 10000))

  // 2. 填错时显示具体原因（docs/05 §4 验收）
  await fillStorage('s3', s3Fields({ 'secret-key': 'wrong-secret' }))
  let r = await testResult()
  check('s3 wrong secret shows the reason', /Access Denied/.test(r), r.split('\n').slice(0, 2).join(' '))
  await shot('01-s3-wrong-secret')
  await fillStorage('webdav', davFields({ password: 'wrong-pass' }))
  r = await testResult()
  check('webdav wrong password shows the reason', /401/.test(r), r.split('\n').slice(0, 3).join(' '))
  await fillStorage('webdav', davFields({ url: DAV.replace(/:\d+$/, ':8099') }))
  r = await testResult()
  check('webdav wrong address shows the reason', /refused|no such host|connect/i.test(r), r.split('\n').slice(0, 3).join(' '))

  // 3. 添加两个存储
  await fillStorage('s3', s3Fields())
  r = await testResult()
  check('s3 test passes', /连接正常/.test(r), r)
  await click('[data-test="save"]')
  check('s3 storage saved', await waitFor(`[...document.querySelectorAll('[data-test^="storage-"]')].some((x) => x.innerText.includes('s3-${suffix}'))`))
  await fillStorage('webdav', davFields())
  r = await testResult()
  check('webdav test passes', /连接正常/.test(r), r)
  await click('[data-test="save"]')
  check('webdav storage saved', await waitFor(`[...document.querySelectorAll('[data-test^="storage-"]')].some((x) => x.innerText.includes('dav-${suffix}'))`))
  await sleep(300)
  await shot('02-storages')

  // 4. 各新建一个仓库，自检通过，下载恢复凭据
  for (const [kind, storageName] of [
    ['s3', `s3-${suffix}`],
    ['webdav', `dav-${suffix}`],
  ]) {
    const repoName = `${kind}-repo-${suffix}`
    await go('/repositories')
    await waitFor(`!!document.querySelector('[data-test="add-repository"]')`)
    await click('[data-test="add-repository"]')
    await waitFor(`!!document.querySelector('[data-test="repo-name"]')`)
    await typeInto('[data-test="repo-name"]', repoName)
    await selectOption('[data-test="repo-storage"]', storageName)
    await typeInto('[data-test="repo-path"]', `m1/${repoName}`)
    await click('[data-test="next"]')
    await waitFor(`!!document.querySelector('[data-test="repo-password"]')`)
    const pw = await evaluate(`document.querySelector('[data-test="repo-password"] input').value`)
    check(`${kind}: password generated`, pw.length === 32)
    await click('[data-test="next"]')
    check(`${kind}: probe says empty`, await waitFor(`!!document.querySelector('[data-test="probe-empty"]')`, 40000))
    await click('[data-test="create"]')
    check(`${kind}: initialized`, await waitFor(`!!document.querySelector('[data-test="created"]')`, 60000))
    const ok = await waitFor(`/自检通过/.test(document.querySelector('[data-test="selftest"]')?.innerText ?? '')`, 120000)
    check(`${kind}: selftest passes`, ok, ok ? '' : await text('[data-test="selftest"]'))
    await shot(`03-${kind}-selftest`)
    await click('[data-test="to-kit"]')
    await waitFor(`!!document.querySelector('[data-test="kit-password"]')`)
    await typeInto('[data-test="kit-password"]', 'not-my-password')
    await click('[data-test="kit-download"]')
    check(`${kind}: kit needs the admin password`, await waitFor(`/当前密码不对/.test(document.querySelector('[data-test="kit-error"]')?.innerText ?? '')`))
    await typeInto('[data-test="kit-password"]', password)
    await click('[data-test="kit-download"]')
    check(`${kind}: kit downloaded`, await waitFor(`!!document.querySelector('[data-test="kit-done"]')`))
    await click('[data-test="done"]')
    await sleep(300)
    check(`${kind}: no reminder for this repository`, await waitFor(`![...document.querySelectorAll('[data-test^="kit-reminder-"]')].some((x) => x.innerText.includes('${repoName}'))`))
  }
  await sleep(1500)
  await shot('04-repositories')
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
