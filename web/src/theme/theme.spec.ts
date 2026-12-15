import { mount } from '@vue/test-utils'
import {
  darkTheme,
  lightTheme,
  NAlert,
  NButton,
  NCard,
  NCheckbox,
  NConfigProvider,
  NInput,
  NSwitch,
  NTag,
} from 'naive-ui'
import { afterEach, describe, expect, it } from 'vitest'
import { h } from 'vue'
import initScript from '../../public/theme-init.js?raw'
import { THEME_KEY, useTheme } from './mode'
import { naiveOverrides } from './naive'
import { rgba, token, TOKENS } from './tokens'

describe('design tokens', () => {
  it('reads both themes from tokens.css', () => {
    expect(token('light', 'primary')).toBe('#3370ff')
    expect(token('light', 'canvas')).toBe('#f5f5f5')
    expect(token('dark', 'canvas')).toBe('#0a0a0a')
    // 深色里没有单独写的变量沿用浅色的值
    expect(token('dark', 'primary')).toBe('#3370ff')
    expect(token('dark', 'r-md')).toBe('12px')
    // 分成几行写的值合成一行
    expect(token('light', 'font')).toMatch(/^'HarmonyOS Sans SC', .*, sans-serif$/)
    expect(() => token('light', 'no-such-token')).toThrow()
  })

  it('rewrites colors in the form Naive UI can parse', () => {
    expect(rgba('#3370ff')).toBe('rgba(51, 112, 255, 1)')
    expect(rgba('#fff', 0.5)).toBe('rgba(255, 255, 255, 0.5)')
    expect(rgba('rgb(0 0 0 / 4%)')).toBe('rgba(0, 0, 0, 0.04)')
    expect(rgba('rgb(51 112 255 / 45%)', 1)).toBe('rgba(51, 112, 255, 1)')
    expect(() => rgba('red')).toThrow()
  })
})

describe('Naive UI theme', () => {
  it.each(['light', 'dark'] as const)('is built from the tokens and renders (%s)', (name) => {
    const overrides = naiveOverrides(name)
    expect(overrides.common?.primaryColor).toBe('#3370ff')
    expect(overrides.common?.bodyColor).toBe(TOKENS[name].canvas)
    expect(overrides.Button?.textColorPrimary).toBe('#fff')

    // 颜色的写法 Naive 认不了时，渲染组件会抛错
    const wrapper = mount({
      render: () =>
        h(
          NConfigProvider,
          { theme: name === 'dark' ? darkTheme : lightTheme, themeOverrides: overrides },
          () => [
            h(NButton, { type: 'primary' }, () => 'primary'),
            h(NButton, { quaternary: true, type: 'error' }, () => 'danger'),
            h(NButton, { text: true, type: 'primary' }, () => 'link'),
            h(NInput),
            h(NAlert, { type: 'warning', title: 'title' }, () => 'body'),
            h(NTag, { type: 'success', bordered: false }, () => 'tag'),
            h(NSwitch),
            h(NCheckbox),
            h(NCard, { title: 'card' }, () => 'content'),
          ],
        ),
    })
    expect(wrapper.findAll('.n-button')).toHaveLength(3)
    expect(wrapper.find('.n-alert').exists()).toBe(true)
  })

  it.each(['light', 'dark'] as const)('keeps the checked radio button readable (%s)', (name) => {
    // 浅色主题里选中格的底色是白色，文字曾经也被设成了白色
    const radio = naiveOverrides(name).Radio
    expect(radio?.buttonTextColorActive).toBe(token(name, 'primary-text'))
    expect(radio?.buttonColorActive).toBe(token(name, 'surface'))
  })
})

describe('theme mode', () => {
  afterEach(() => {
    useTheme().setMode('system')
    localStorage.clear()
    document.documentElement.removeAttribute('data-theme')
  })

  it('applies the chosen mode and remembers it', () => {
    const { mode, resolved, setMode } = useTheme()
    setMode('dark')
    expect(resolved.value).toBe('dark')
    expect(document.documentElement.dataset.theme).toBe('dark')
    expect(localStorage.getItem(THEME_KEY)).toBe('dark')

    setMode('light')
    expect(document.documentElement.dataset.theme).toBe('light')

    // 跟随系统不占用存储；jsdom 里没有 matchMedia，按浅色
    setMode('system')
    expect(mode.value).toBe('system')
    expect(localStorage.getItem(THEME_KEY)).toBeNull()
    expect(document.documentElement.dataset.theme).toBe('light')
  })

  it('agrees with the script that runs before the first paint', () => {
    const run = new Function(initScript) as () => void
    expect(initScript).toContain(`'${THEME_KEY}'`)

    for (const saved of ['dark', 'light'] as const) {
      localStorage.setItem(THEME_KEY, saved)
      document.documentElement.removeAttribute('data-theme')
      run()
      expect(document.documentElement.dataset.theme).toBe(saved)
    }
    localStorage.clear()
    run()
    expect(document.documentElement.dataset.theme).toBe('light')
  })
})
