// M2 的验收（docs/05 §5）：用无头 Edge 在页面上走一遍，备份数据量、快照数等用接口核对。
//   准备：通过接口建 S3、WebDAV 两个存储和各一个仓库（M1 已经在界面上验收过这部分）
//   1. 界面上新建一个带两个目标的任务（目录树选源目录、排除规则、计划、保留最近 2 个）
//   2. 立即运行：运行详情里看到实时进度，两个目标各生成一个快照
//   3. 改动几个文件后再运行：两个目标各有第二个快照，第二次新增的数据量与改动的大小相当
//   4. 计划设成几分钟之后，到点自动运行（触发方式是“定时”）
//   5. 锁定一个快照，再备份一次：每个目标只剩 2 个未锁定的快照，锁定的仍然在
//   6. 让一个目标的存储不可用：另一个照常完成，整次运行显示“部分成功”
//   7. 运行中点取消，记录显示“已取消”；随后再次运行能成功（仓库锁已经释放）
//
// 用法：
//   fn 上的验收实例（deploy.sh <目录> <端口> test）：
//     EASYBACKUP_URL=http://192.168.10.78:18810 EASYBACKUP_PASS=... SOURCE_NAME=testdata SOURCE_DAV=http://192.168.10.78:18890 node dev/m2/ui-check.mjs
//   本机（dev/endpoints.sh 的测试端点）：TEST_S3=http://127.0.0.1:19000 TEST_DAV=http://127.0.0.1:19001 SOURCE_DIR=<EASYBACKUP_SOURCE_ROOT>/photos
// 通过时退出码是 0。
import { spawn } from 'node:child_process'
import { mkdirSync, mkdtempSync, writeFileSync } from 'node:fs'
import { randomBytes } from 'node:crypto'
import { tmpdir } from 'node:os'
import { join } from 'node:path'

const origin = process.env.EASYBACKUP_URL || 'http://127.0.0.1:18810'
const user = process.env.EASYBACKUP_USER || 'admin'
const password = process.env.EASYBACKUP_PASS
if (!password) throw new Error('set EASYBACKUP_PASS')
const S3 = process.env.TEST_S3 || 'http://eb-s3:9000'
const DAV = process.env.TEST_DAV || 'http://eb-dav:8080'
// 源目录里的子目录名（容器里是 /sources/<SOURCE_NAME>）。写文件用 SOURCE_DIR（本机路径）或 SOURCE_DAV（fn 上的 eb-src）
const SOURCE_NAME = process.env.SOURCE_NAME || 'photos'
const SOURCE_DIR = process.env.SOURCE_DIR
const SOURCE_DAV = process.env.SOURCE_DAV
const edge = process.env.EDGE || 'C:/Program Files (x86)/Microsoft/Edge/Application/msedge.exe'
const shots = process.env.SHOTS_DIR || 'dev/data/m2-check'
mkdirSync(shots, { recursive: true })
const port = 9353
const sleep = (ms) => new Promise((r) => setTimeout(r, ms))
const suffix = Date.now().toString(36)

// ---- 源目录 ----
// 写文件：files 是 [相对于源目录的路径, 字节数]。SOURCE_DIR 是本机目录；SOURCE_DAV 是 fn 上 eb-src 的地址
// （deploy/test/compose.yaml，同一个卷只读挂在 /sources/testdata）
async function writeFiles(files) {
  for (const [name, size] of files) {
    if (SOURCE_DIR) {
      const p = join(SOURCE_DIR, name)
      mkdirSync(join(p, '..'), { recursive: true })
      writeFileSync(p, randomBytes(size))
      continue
    }
    if (!SOURCE_DAV) throw new Error('set SOURCE_DIR or SOURCE_DAV')
    const parts = name.split('/')
    for (let i = 1; i < parts.length; i++) await fetch(`${SOURCE_DAV}/${parts.slice(0, i).join('/')}`, { method: 'MKCOL' })
    const res = await fetch(`${SOURCE_DAV}/${name}`, { method: 'PUT', body: randomBytes(size) })
    if (!res.ok) throw new Error(`PUT ${name}: ${res.status}`)
  }
}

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
  const data = text ? JSON.parse(text) : undefined
  if (!res.ok) throw new Error(`${method} ${path}: ${res.status} ${text}`)
  return data
}
async function waitGroup(planId, groupId, ms = 240000) {
  const t0 = Date.now()
  while (Date.now() - t0 < ms) {
    const runs = (await call('GET', `/runs?planId=${planId}&limit=50`)).filter((r) => r.groupId === groupId)
    if (runs.length && runs.every((r) => !['queued', 'running'].includes(r.status))) return runs.reverse()
    await sleep(1000)
  }
  throw new Error('group did not finish')
}
const lastGroup = async (planId) => (await call('GET', `/plans/${planId}`)).lastRun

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
const text = (sel) => evaluate(`document.querySelector('${sel}')?.innerText ?? ''`)
const go = (path) => send('Page.navigate', { url: origin + path })
async function shot(name) {
  const { data } = await send('Page.captureScreenshot', { format: 'png' })
  writeFileSync(join(shots, `${name}.png`), Buffer.from(data, 'base64'))
}
async function selectOption(sel, label) {
  await click(`${sel} .n-base-selection`)
  await waitFor(`!!document.querySelector('.n-base-select-option')`)
  const ok = await evaluate(
    `(() => { const o = [...document.querySelectorAll('.n-base-select-option')].find((x) => x.innerText.trim() === ${JSON.stringify(label)}); if (!o) return false; o.click(); return true })()`,
  )
  await sleep(150)
  return ok
}
const dialogButton = (label) =>
  evaluate(
    `(() => { const b = [...document.querySelectorAll('.n-dialog .n-button')].find((x) => x.innerText.includes(${JSON.stringify(label)})); if (!b) return false; b.click(); return true })()`,
  )
// 目录树里勾选名为 name 的一项
const checkDir = (name) =>
  evaluate(
    `(() => { const n = [...document.querySelectorAll('[data-test="dir-tree"] .n-tree-node')].find((x) => x.querySelector('.n-tree-node-content__text')?.innerText.trim() === ${JSON.stringify(name)}); if (!n) return false; n.querySelector('.n-checkbox').click(); return true })()`,
  )

const results = []
function check(name, ok, detail = '') {
  results.push({ name, ok })
  console.log(`${new Date().toISOString().slice(11, 19)} ${ok ? 'ok  ' : 'FAIL'} ${name}${detail ? ` (${detail})` : ''}`)
}
const MiB = 1 << 20
const pad = (n) => String(n).padStart(2, '0')

try {
  await send('Page.enable')
  await send('Runtime.enable')
  await send('Emulation.setDeviceMetricsOverride', { width: 1440, height: 900, deviceScaleFactor: 1, mobile: false })

  // 准备：源文件、存储、仓库（接口）
  await writeFiles(Array.from({ length: 6 }, (_, i) => [`m2-${suffix}/img${i}.bin`, 2 * MiB]).concat([[`m2-${suffix}/skip.tmp`, 4096]]))
  await call('POST', '/auth/login', { username: user, password })
  const s3 = await call('POST', '/storages', {
    name: `m2-s3-${suffix}`,
    type: 's3',
    s3: { preset: 'minio', endpoint: S3, bucket: 'eb-test', accessKey: 'eb-test-key' },
    secretKey: 'eb-test-secret-123',
  })
  const dav = await call('POST', '/storages', {
    name: `m2-dav-${suffix}`,
    type: 'webdav',
    webdav: { url: DAV, user: 'eb-dav' },
    password: 'eb-dav-pass-123',
  })
  const pw = (await call('GET', '/repositories/password')).password
  const r1 = (await call('POST', '/repositories', { name: `m2-s3-${suffix}`, storageId: s3.id, path: `m2/${suffix}`, password: pw, selftest: false })).repository
  const r2 = (await call('POST', '/repositories', { name: `m2-dav-${suffix}`, storageId: dav.id, path: `m2/${suffix}`, password: pw, selftest: false })).repository
  check('setup: two repositories', !!r1.id && !!r2.id)

  // 登录
  await go('/login')
  await waitFor(`!!document.querySelector('[data-test="username"]')`)
  await typeInto('[data-test="username"]', user)
  await typeInto('[data-test="password"]', password)
  await click('[data-test="submit"]')
  check('login', await waitFor(`location.pathname === '/overview'`))

  // 1. 新建任务
  const planName = `m2-${suffix}`
  await go('/plans')
  await waitFor(`!!document.querySelector('[data-test="add-plan"]')`)
  await click('[data-test="add-plan"]')
  await waitFor(`!!document.querySelector('[data-test="plan-name"]')`)
  await typeInto('[data-test="plan-name"]', planName)
  check('dir tree lists the source', await waitFor(`[...document.querySelectorAll('[data-test="dir-tree"] .n-tree-node')].some((x) => x.innerText.includes(${JSON.stringify(SOURCE_NAME)}))`))
  // 展开源目录，勾选这次的子目录
  await evaluate(
    `(() => { const n = [...document.querySelectorAll('[data-test="dir-tree"] .n-tree-node')].find((x) => x.innerText.trim() === ${JSON.stringify(SOURCE_NAME)}); n?.querySelector('.n-tree-node-switcher')?.click(); return !!n })()`,
  )
  await waitFor(`[...document.querySelectorAll('[data-test="dir-tree"] .n-tree-node')].some((x) => x.innerText.trim() === 'm2-${suffix}')`)
  check('select a source directory', await checkDir(`m2-${suffix}`))
  check('selected path shown', await waitFor(`/m2-${suffix}/.test(document.querySelector('[data-test="selected-sources"]')?.innerText ?? '')`))
  await typeInto('[data-test="plan-excludes"]', '*.tmp')
  await shot('01-plan-sources')
  await click('[data-test="next"]')
  await waitFor(`!!document.querySelector('[data-test="target-${r1.id}"]')`)
  await click(`[data-test="target-${r1.id}"] .n-checkbox`)
  await click(`[data-test="target-${r2.id}"] .n-checkbox`)
  check('target order shown', await waitFor(`!!document.querySelector('[data-test="target-order"]')`))
  await click('[data-test="next"]')
  // 手动；保留：最近 2 个，其余 0
  await click('[data-test="kind-manual"]')
  for (const k of ['last', 'hourly', 'daily', 'weekly', 'monthly', 'yearly']) await typeInto(`[data-test="keep-${k}"]`, k === 'last' ? '2' : '0')
  await shot('02-plan-schedule')
  await click('[data-test="next"]')
  await click('[data-test="save"]')
  check('plan created', await waitFor(`[...document.querySelectorAll('[data-test^="plan-link-"]')].some((x) => x.innerText === ${JSON.stringify(planName)})`))
  const plan = (await call('GET', '/plans')).find((p) => p.name === planName)
  check('plan saved with two targets, excludes and retention',
    plan?.targets.length === 2 && plan.targets[0].repositoryId === r1.id && plan.excludes[0] === '*.tmp' && plan.retention.last === 2 && !plan.retention.daily && plan.sources[0] === `${SOURCE_NAME}/m2-${suffix}`,
    JSON.stringify(plan?.retention))
  await shot('03-plans')

  // 2. 立即运行，运行详情里看到实时进度
  await go(`/plans/${plan.id}`)
  await waitFor(`!!document.querySelector('[data-test="run"]')`)
  await click('[data-test="run"]')
  await waitFor(`!!document.querySelector('[data-test="recent-run"]')`, 10000)
  let lg = await lastGroup(plan.id)
  await go(`/runs?planId=${plan.id}`)
  await waitFor(`!!document.querySelector('[data-test^="run-row-"]')`)
  const runs1 = (await call('GET', `/runs?planId=${plan.id}`)).filter((r) => r.groupId === lg.groupId).reverse()
  await go(`/runs/${runs1[0].id}`)
  const sawProgress = await waitFor(`!!document.querySelector('[data-test="progress"] .n-progress')`, 30000)
  check('live progress on the run page', sawProgress)
  if (sawProgress) await shot('04-run-progress')
  let group = await waitGroup(plan.id, lg.groupId)
  check('first run: both targets succeed', group.length === 2 && group.every((r) => r.status === 'success'), group.map((r) => `${r.status} ${r.error ?? ''}`).join(', '))
  const added1 = group.map((r) => r.summary.backup?.data_added ?? 0)
  check('first run: each target added about 12 MiB', added1.every((n) => n > 11 * MiB && n < 13 * MiB), added1.join(', '))
  await waitFor(`/成功/.test(document.querySelector('[data-test="run-status"]')?.innerText ?? '')`, 10000)
  check('run page shows the stats', await waitFor(`!!document.querySelector('[data-test="stats"]')`, 10000))
  check('run page shows the log', /snapshot [0-9a-f]{64}/.test(await text('[data-test="run-log"]')))
  await shot('05-run-done')

  // 3. 改动几个文件再运行：新增的数据量与改动的大小相当（改 1 个 2 MiB，加 1 个 1 MiB）
  await writeFiles([[`m2-${suffix}/img0.bin`, 2 * MiB], [`m2-${suffix}/new.bin`, 1 * MiB]])
  await call('POST', `/plans/${plan.id}/run`)
  lg = await lastGroup(plan.id)
  group = await waitGroup(plan.id, lg.groupId)
  const added2 = group.map((r) => r.summary.backup?.data_added ?? 0)
  check('second run: data added matches the change (3 MiB)', group.every((r) => r.status === 'success') && added2.every((n) => n > 2.8 * MiB && n < 3.4 * MiB), added2.join(', '))
  let snaps = await call('GET', `/plans/${plan.id}/snapshots`)
  const count = (rid, list = snaps) => list.filter((s) => s.repositoryId === rid).length
  check('two snapshots on each target', count(r1.id) === 2 && count(r2.id) === 2, `${count(r1.id)} ${count(r2.id)}`)
  check('excluded file not backed up', !snaps.some((s) => s.paths.some((p) => p.includes('skip.tmp'))))

  // 版本列表、目标切换
  await go(`/plans/${plan.id}`)
  check('versions listed', await waitFor(`document.querySelectorAll('[data-test^="snapshot-"]').length === 2`))
  await click(`[data-test="tab-${r2.id}"]`)
  check('switch target', await waitFor(`/${r2.name.replace(/[-]/g, '\\-')}/.test(document.querySelector('.versions .card-head')?.innerText ?? '')`))
  await click(`[data-test="tab-${r1.id}"]`)

  // 5. 锁定 s3 上最早的快照，再运行一次：保留最近 2 个，锁定的仍然在
  const oldest = snaps.filter((s) => s.repositoryId === r1.id).sort((a, b) => a.time.localeCompare(b.time))[0]
  await waitFor(`!!document.querySelector('[data-test="pin-${oldest.shortId}"]')`)
  await click(`[data-test="pin-${oldest.shortId}"]`)
  const pinOk = await waitFor(`document.querySelectorAll('[data-test="pinned"]').length === 1`, 30000)
  check('pin from the versions list', pinOk, pinOk ? '' : await text('.n-message'))
  if (!pinOk) {
    await shot('debug-pin')
    console.log('     dom', await evaluate(`[...document.querySelectorAll('[data-test^="snapshot-"]')].map((x) => x.getAttribute('data-test') + ':' + x.innerText.replace(/\s+/g, ' ')).join(' | ')`))
  }
  await call('POST', `/plans/${plan.id}/run`)
  lg = await lastGroup(plan.id)
  group = await waitGroup(plan.id, lg.groupId)
  snaps = await call('GET', `/plans/${plan.id}/snapshots`)
  const s3snaps = snaps.filter((s) => s.repositoryId === r1.id)
  check('retention keeps 2 + the pinned one on s3, 2 on webdav',
    s3snaps.length === 3 && s3snaps.filter((s) => s.pinned).length === 1 && count(r2.id) === 2,
    `${s3snaps.length} (${s3snaps.filter((s) => s.pinned).length} pinned) / ${count(r2.id)}`)
  // s3 上锁定的那个由 eb-keep 保留，最近 2 个是新的两个，没有要删的；webdav 上删掉最早的一个
  check('run summary says a snapshot was removed on webdav', (group[1].summary.removed ?? 0) === 1, JSON.stringify(group.map((r) => r.summary.removed ?? 0)))
  await go(`/plans/${plan.id}`)
  await waitFor(`document.querySelectorAll('[data-test^="snapshot-"]').length === 3`)
  await shot('06-plan-detail')

  // 4. 计划：设成 2 分钟之后的这一刻，到点自动运行（服务端按容器的时区算，这里用接口给出的下一次时刻核对）
  const preview = await call('GET', `/schedule/preview?cron=${encodeURIComponent('* * * * *')}&count=3`)
  // 两三分钟之后的那一分钟，按容器的时区写成 cron
  const at = new Date(preview.next[2])
  const parts = new Intl.DateTimeFormat('en-GB', { timeZone: preview.timezone, hour: '2-digit', minute: '2-digit', hourCycle: 'h23' }).formatToParts(at)
  const hh = Number(parts.find((p) => p.type === 'hour').value)
  const mm = Number(parts.find((p) => p.type === 'minute').value)
  await go('/plans')
  await waitFor(`!!document.querySelector('[data-test="edit-${plan.id}"]')`)
  await click(`[data-test="edit-${plan.id}"]`)
  await waitFor(`!!document.querySelector('[data-test="plan-name"]')`)
  await click('[data-test="next"]')
  await click('[data-test="next"]')
  await click('[data-test="kind-custom"]')
  await waitFor(`!!document.querySelector('[data-test="cron"]')`)
  await typeInto('[data-test="cron"]', `${mm} ${hh} * * *`)
  check('next runs preview', await waitFor(`/${pad(hh)}:${pad(mm)}/.test(document.querySelector('[data-test="next-runs"]')?.innerText ?? '')`, 5000), await text('[data-test="next-runs"]'))
  await click('[data-test="save-now"]')
  await waitFor(`!document.querySelector('[data-test="plan-dialog"]')`)
  const p2 = await call('GET', `/plans/${plan.id}`)
  check('cron saved', p2.cron === `${mm} ${hh} * * *` && !!p2.nextRunAt, `${p2.cron} next ${p2.nextRunAt}`)
  const before = lg.groupId
  const t0 = Date.now()
  let scheduled
  while (Date.now() - t0 < 200000) {
    const l = await lastGroup(plan.id)
    if (l && l.groupId !== before) {
      scheduled = l
      break
    }
    await sleep(2000)
  }
  if (scheduled) {
    group = await waitGroup(plan.id, scheduled.groupId)
    check('scheduled run fired and succeeded', group.every((r) => r.trigger === 'schedule' && r.status === 'success'), group.map((r) => `${r.trigger} ${r.status}`).join(', '))
  } else check('scheduled run fired and succeeded', false, 'no run within 200 s')
  await call('PUT', `/plans/${plan.id}`, { ...planInput(p2), cron: '' })

  // 6. 一个目标的存储不可用：部分成功
  await call('PUT', `/storages/${dav.id}`, { name: dav.name, type: 'webdav', webdav: { url: DAV.replace(/:\d+$/, ':8099'), user: 'eb-dav' } })
  await go('/plans')
  await waitFor(`!!document.querySelector('[data-test="run-${plan.id}"]')`)
  await click(`[data-test="run-${plan.id}"]`)
  await sleep(1000)
  lg = await lastGroup(plan.id)
  group = await waitGroup(plan.id, lg.groupId)
  check('one target down: the other succeeds, overall partial',
    group[0].status === 'success' && group[1].status === 'failed' && (await lastGroup(plan.id)).status === 'partial',
    group.map((r) => r.status).join(', '))
  check('plans list shows partial', await waitFor(`/部分成功/.test(document.querySelector('[data-test="last-${plan.id}"]')?.innerText ?? '')`, 15000))
  await go('/runs')
  await waitFor(`!!document.querySelector('[data-test="expand-${group[0].id}"]')`)
  check('runs list groups the two targets', await click(`[data-test="expand-${group[0].id}"]`) && (await waitFor(`document.querySelectorAll('[data-test^="run-child-"]').length >= 2`)))
  await shot('07-runs')
  await go(`/runs/${group[1].id}`)
  check('failed target shows the reason', await waitFor(`/refused|connect|8099/i.test(document.querySelector('[data-test="run-error"]')?.innerText ?? '')`))
  await call('PUT', `/storages/${dav.id}`, { name: dav.name, type: 'webdav', webdav: { url: DAV, user: 'eb-dav' } })

  // 7. 取消：放 120 MiB 进去，运行中在运行详情里点取消
  await writeFiles(Array.from({ length: 60 }, (_, i) => [`m2-${suffix}/big/b${i}.bin`, 2 * MiB]))
  await call('PUT', `/plans/${plan.id}`, { ...planInput(p2), cron: '', targets: [r1.id] })
  await call('POST', `/plans/${plan.id}/run`)
  lg = await lastGroup(plan.id)
  const runId = (await call('GET', `/runs?planId=${plan.id}&limit=5`)).find((r) => r.groupId === lg.groupId).id
  await go(`/runs/${runId}`)
  await waitFor(`!!document.querySelector('[data-test="progress"]')`, 30000)
  await click('[data-test="cancel"]')
  await waitFor(`!!document.querySelector('.n-dialog')`)
  await dialogButton('取消运行')
  check('cancelled', await waitFor(`/已取消/.test(document.querySelector('[data-test="run-status"]')?.innerText ?? '')`, 60000), await text('[data-test="run-status"]'))
  await shot('08-cancelled')
  await call('POST', `/plans/${plan.id}/run`)
  lg = await lastGroup(plan.id)
  group = await waitGroup(plan.id, lg.groupId)
  check('runs again after cancel (lock released)', group[0].status === 'success', `${group[0].status} ${group[0].error ?? ''}`)
} catch (e) {
  check('script', false, e.message)
} finally {
  if (consoleLines.size) console.log('console:\n  ' + [...consoleLines].join('\n  '))
  ws.close()
  browser.kill()
}

function planInput(p) {
  return {
    name: p.name,
    enabled: p.enabled,
    sources: p.sources,
    excludes: p.excludes,
    options: p.options,
    cron: p.cron,
    retention: p.retention,
    targets: p.targets.map((t) => t.repositoryId),
  }
}

const failed = results.filter((r) => !r.ok).length
console.log(failed ? `${failed} check(s) failed` : 'all m2 checks passed')
process.exit(failed ? 1 : 0)
