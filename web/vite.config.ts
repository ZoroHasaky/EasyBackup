import { fileURLToPath, URL } from 'node:url'
import vue from '@vitejs/plugin-vue'
import { defineConfig } from 'vitest/config'

// 构建产物直接输出到服务端的 embed 目录，由 Go 二进制托管（docs/04 §1）。
// public/.keep 会被复制过去，保证 go:embed 在清空目录后仍有占位文件。
export default defineConfig({
  plugins: [vue()],
  resolve: {
    alias: { '@': fileURLToPath(new URL('./src', import.meta.url)) },
  },
  build: {
    outDir: fileURLToPath(new URL('../server/internal/webui/dist', import.meta.url)),
    emptyOutDir: true,
  },
  server: {
    // 开发时接口转发到本机的服务端；要连别的实例时设置 EASYBACKUP_DEV_API，例如 http://192.168.1.10:8810
    proxy: {
      '/api': { target: process.env.EASYBACKUP_DEV_API ?? 'http://127.0.0.1:8810' },
    },
  },
  test: {
    environment: 'jsdom',
    // 界面上的时间按浏览器的时区显示，测试里的期望值是按北京时间写的。CI 的机器是 UTC，固定成同一个时区
    env: { TZ: 'Asia/Shanghai' },
    // 测试里样式文件默认当作空文件。设计变量是从 tokens.css 的原文解析的（src/theme/tokens.ts），要读到内容
    css: { include: [/\/styles\/tokens\.css/] },
  },
})
