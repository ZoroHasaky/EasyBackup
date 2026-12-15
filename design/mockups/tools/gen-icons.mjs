// 把产品的图标表 web/src/icons/material.ts 转成渲染图用的 assets/icons.js（全局变量 EB_ICONS）。
// 渲染图和产品用同一份图标，不另外维护。render.sh 每次导出前都会运行它。
import { readFileSync, writeFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'

const src = readFileSync(fileURLToPath(new URL('../../../web/src/icons/material.ts', import.meta.url)), 'utf8')
const body = src.slice(src.indexOf('{'), src.lastIndexOf('}') + 1)
// material.ts 的内容是一个对象字面量，键和值都是普通的 JS 字面量
const icons = new Function(`return ${body}`)()
const out = Object.fromEntries(
  Object.entries(icons).map(([k, paths]) => [k, paths.map((d) => `<path d="${d}"/>`).join('')]),
)
writeFileSync(
  fileURLToPath(new URL('../assets/icons.js', import.meta.url)),
  `// 由 tools/gen-icons.mjs 从 web/src/icons/material.ts 生成，不要手改。\nconst EB_ICONS = ${JSON.stringify(out)}\n`,
)
