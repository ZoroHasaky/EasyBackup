import { createI18n } from 'vue-i18n'
import zhCN from './zh-CN'

export type MessageSchema = typeof zhCN

// 默认简体中文，英文在 v1.0 之后（W-05）（docs/04 §1）。vue-i18n 11 默认用 JIT 编译文案，不需要 eval，符合 CSP。
export function createAppI18n() {
  return createI18n<[MessageSchema], 'zh-CN'>({
    legacy: false,
    locale: 'zh-CN',
    fallbackLocale: 'zh-CN',
    messages: { 'zh-CN': zhCN },
  })
}

export const i18n = createAppI18n()
