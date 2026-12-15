import css from '@/styles/tokens.css?raw'

// 设计变量的取值（styles/tokens.css）。样式里直接写 var(--eb-*)；这里给用不了 CSS 变量的地方：
// Naive UI 的主题（它要对颜色做运算）。取值是从那份 CSS 里解析出来的，所以只有一处定义。
export type ThemeName = 'light' | 'dark'

const source = css.replace(/\/\*[\s\S]*?\*\//g, '')

function block(selector: RegExp): Record<string, string> {
  const out: Record<string, string> = {}
  const body = selector.exec(source)?.[1] ?? ''
  for (const m of body.matchAll(/--eb-([a-z0-9-]+)\s*:\s*([^;]+);/g)) {
    out[m[1]!] = m[2]!.replace(/\s+/g, ' ').trim()
  }
  return out
}

const light = block(/:root\s*\{([^}]*)\}/)
// 深色只写了与浅色不同的变量
const dark = { ...light, ...block(/:root\[data-theme=['"]dark['"]\]\s*\{([^}]*)\}/) }

export const TOKENS: Record<ThemeName, Readonly<Record<string, string>>> = { light, dark }

/** 取一个变量的值，名字不带 --eb- 前缀。名字写错时报错，不返回空串。 */
export function token(theme: ThemeName, name: string): string {
  const v = TOKENS[theme][name]
  if (v === undefined) throw new Error(`unknown design token: ${name}`)
  return v
}

/**
 * 把颜色写成 rgba(r, g, b, a)。Naive UI 只认十六进制和带逗号的写法，认不了 rgb(0 0 0 / 4%)。
 * alpha 传了就替换原来的透明度。
 */
export function rgba(color: string, alpha?: number): string {
  let r: number, g: number, b: number
  let a = 1
  const hex = /^#([0-9a-f]{3}|[0-9a-f]{6})$/i.exec(color)?.[1]
  const fn = /^rgb\(\s*(\d+)\s+(\d+)\s+(\d+)\s*(?:\/\s*([\d.]+)(%?)\s*)?\)$/.exec(color)
  if (hex) {
    const full = hex.length === 3 ? [...hex].map((c) => c + c).join('') : hex
    r = parseInt(full.slice(0, 2), 16)
    g = parseInt(full.slice(2, 4), 16)
    b = parseInt(full.slice(4, 6), 16)
  } else if (fn) {
    r = Number(fn[1])
    g = Number(fn[2])
    b = Number(fn[3])
    if (fn[4] !== undefined) a = Number(fn[4]) / (fn[5] ? 100 : 1)
  } else {
    throw new Error(`unsupported color: ${color}`)
  }
  return `rgba(${r}, ${g}, ${b}, ${alpha ?? a})`
}
