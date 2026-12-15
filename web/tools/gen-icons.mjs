// 生成产品用的图标表 src/icons/material.ts。图标是 Material Icons 的圆角版（Apache-2.0），与 EasyCam 是同一套。来源是 npm 包 @material-design-icons/svg 的压缩包，脚本直接读压缩包，
// 不需要把这个包装进 node_modules：
//
//   curl -L -o svg.tgz https://registry.npmjs.org/@material-design-icons/svg/-/svg-0.14.15.tgz
//   node tools/gen-icons.mjs svg.tgz
//
// 要加图标时，在下面的 NAMES 里加上名字（https://fonts.google.com/icons 里的名字），再运行一次。
// 压缩包要和 npm 上公布的校验值一致；只接受由 <path d> 和 <circle> 组成的 24×24 图标，其他内容一律报错，不写进输出。
import { createHash } from 'node:crypto'
import { readFileSync, writeFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { gunzipSync } from 'node:zlib'
import * as prettier from 'prettier'

const NAMES = [
  'add',
  'chat',
  'mail',
  'send',
  'webhook',
  'arrow_back',
  'backup',
  'brightness_auto',
  'check',
  'check_circle',
  'chevron_left',
  'chevron_right',
  'close',
  'cloud',
  'cloud_upload',
  'content_copy',
  'dark_mode',
  'dashboard',
  'delete',
  'download',
  'edit',
  'error_outline',
  'event_repeat',
  'expand_more',
  'folder',
  'folder_open',
  'history',
  'info',
  'inventory_2',
  'key',
  'light_mode',
  'lock',
  'lock_open',
  'logout',
  'manage_accounts',
  'more_horiz',
  'notifications',
  'pause',
  'person',
  'play_arrow',
  'refresh',
  'restore',
  'schedule',
  'search',
  'settings',
  'settings_backup_restore',
  'shield',
  'stop',
  'storage',
  'sync',
  'tune',
  'verified_user',
  'visibility',
  'visibility_off',
  'warning',
]

// svg-0.14.15.tgz 在 npm 上的 dist.integrity
const INTEGRITY =
  'sha512-6nbjwGwyJnphwQUscJAYqw1Tk6+W8KvsgOAeyVgzIFXVsHfgX5XyplTUcZ29wbcTUysMMyCUi1LYpmFKA/e61g=='

const [archive] = process.argv.slice(2)
if (!archive) {
  console.error('usage: node tools/gen-icons.mjs <@material-design-icons/svg 的 .tgz>')
  process.exit(2)
}
const packed = readFileSync(archive)
if (`sha512-${createHash('sha512').update(packed).digest('base64')}` !== INTEGRITY) {
  console.error('the archive is not @material-design-icons/svg 0.14.15 (integrity mismatch)')
  process.exit(1)
}

/** 读出 tar 里的普通文件。npm 的包都是 ustar 格式，这里的路径很短，不涉及长文件名的扩展头。 */
function* tarFiles(buf) {
  for (let off = 0; off + 512 <= buf.length;) {
    const head = buf.subarray(off, off + 512)
    if (head.every((b) => b === 0)) return
    const text = (from, to) => {
      const s = head.subarray(from, to)
      const end = s.indexOf(0)
      return s.subarray(0, end < 0 ? s.length : end).toString('utf8')
    }
    const size = parseInt(text(124, 136).trim(), 8) || 0
    const prefix = text(345, 500)
    const name = prefix ? `${prefix}/${text(0, 100)}` : text(0, 100)
    const type = head[156]
    if (type === 0 || type === 0x30) yield { name, data: buf.subarray(off + 512, off + 512 + size) }
    off += 512 + Math.ceil(size / 512) * 512
  }
}

const SHAPE = /<path d="([A-Za-z0-9 .,-]+)"\/>|<circle cx="([0-9.]+)" cy="([0-9.]+)" r="([0-9.]+)"\/>/g
const SVG = new RegExp(
  `^<svg xmlns="http://www\\.w3\\.org/2000/svg" width="24" height="24" viewBox="0 0 24 24">((?:${SHAPE.source})+)</svg>\\s*$`,
)

const num = (n) => String(Math.round(n * 1000) / 1000)
/** 圆写成两段圆弧，这样一个图标只有路径一种形状 */
const circle = (cx, cy, r) =>
  `M${num(cx - r)} ${num(cy)}a${r} ${r} 0 1 0 ${num(r * 2)} 0a${r} ${r} 0 1 0 ${num(-r * 2)} 0z`

const wanted = new Map(NAMES.map((n) => [`package/round/${n}.svg`, n]))
const icons = {}
const bad = []
for (const { name, data } of tarFiles(gunzipSync(packed))) {
  const icon = wanted.get(name)
  if (!icon) continue
  const m = SVG.exec(data.toString('utf8'))
  if (!m) {
    bad.push(icon)
    continue
  }
  icons[icon] = [...m[1].matchAll(SHAPE)].map(([, d, cx, cy, r]) =>
    d !== undefined ? d : circle(Number(cx), Number(cy), Number(r)),
  )
}
const missing = NAMES.filter((n) => !icons[n] && !bad.includes(n))
if (bad.length || missing.length) {
  if (bad.length) console.error('unexpected svg content: ' + bad.join(', '))
  if (missing.length) console.error('not in the archive: ' + missing.join(', '))
  process.exit(1)
}

const out = fileURLToPath(new URL('../src/icons/material.ts', import.meta.url))
const body = [...NAMES].sort().map((n) => `${JSON.stringify(n)}: ${JSON.stringify(icons[n])},`)
const source = `// 由 tools/gen-icons.mjs 生成，不要手改。Material Icons 圆角版（Apache-2.0），与 EasyCam 的图标是同一套。
// 每个图标是 24×24 画布上的一组路径（<path> 的 d）。
export const ICONS = {
${body.join('\n')}
} as const satisfies Record<string, readonly string[]>

export type IconName = keyof typeof ICONS
`
writeFileSync(out, await prettier.format(source, { ...(await prettier.resolveConfig(out)), filepath: out }))
console.log(`${NAMES.length} icons -> ${out}`)
