// 在页面第一次绘制之前定下深浅色，否则深色下打开页面会先闪一下浅色。只做这一件事：
// 切换主题、跟随系统的变化在 src/theme/mode.ts，存储键（easybackup.theme）和判断与那边一致。
// CSP 不允许内联脚本（docs/04 §4），所以是单独的文件，由 index.html 在样式之前引入。
;(function () {
  let mode = null
  try {
    mode = localStorage.getItem('easybackup.theme')
  } catch {
    // 浏览器禁用了本地存储：按跟随系统处理
  }
  const systemDark = typeof matchMedia === 'function' && matchMedia('(prefers-color-scheme: dark)').matches
  const dark = mode === 'dark' || (mode !== 'light' && systemDark)
  document.documentElement.setAttribute('data-theme', dark ? 'dark' : 'light')
})()
