import { computed, readonly, ref } from 'vue'
import { token, type ThemeName } from './tokens'

// 外观主题：跟随系统（默认）、浅色、深色，选择保存在浏览器本地。生效的方式是写 <html data-theme>，
// styles/tokens.css 按它切换变量。页面第一次绘制之前由 public/theme-init.js 先写一次（那时这个模块还没有加载），
// 两处的存储键和判断要一致（theme.spec.ts 里有检查）。
export type ThemeMode = 'system' | 'light' | 'dark'
export const THEME_MODES: readonly ThemeMode[] = ['system', 'light', 'dark']
export const THEME_KEY = 'easybackup.theme'

function savedMode(): ThemeMode {
  try {
    const v = localStorage.getItem(THEME_KEY)
    return v === 'light' || v === 'dark' ? v : 'system'
  } catch {
    // 浏览器禁用了本地存储
    return 'system'
  }
}

const systemQuery = typeof matchMedia === 'function' ? matchMedia('(prefers-color-scheme: dark)') : undefined
const mode = ref<ThemeMode>(savedMode())
const systemDark = ref(!!systemQuery?.matches)
const resolved = computed<ThemeName>(() =>
  mode.value === 'system' ? (systemDark.value ? 'dark' : 'light') : mode.value,
)

function apply() {
  document.documentElement.dataset.theme = resolved.value
  // 手机浏览器的地址栏、状态栏跟着画布的颜色
  document.querySelector('meta[name="theme-color"]')?.setAttribute('content', token(resolved.value, 'canvas'))
}

function setMode(m: ThemeMode) {
  mode.value = m
  try {
    if (m === 'system') localStorage.removeItem(THEME_KEY)
    else localStorage.setItem(THEME_KEY, m)
  } catch {
    // 存不了时这次仍然生效，刷新后回到跟随系统
  }
  apply()
}

/** 应用启动时调用一次：写上当前主题，之后系统的深浅色变了也跟着变。 */
export function initTheme() {
  const onChange = (e: MediaQueryListEvent) => {
    systemDark.value = e.matches
    apply()
  }
  // Safari 13 及以前只有 addListener
  if (systemQuery?.addEventListener) systemQuery.addEventListener('change', onChange)
  else systemQuery?.addListener?.(onChange)
  apply()
}

export function useTheme() {
  return { mode: readonly(mode), resolved, setMode }
}
