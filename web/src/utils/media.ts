import { onBeforeUnmount, ref } from 'vue'

/** 媒体查询是否成立，随窗口变化更新。没有 matchMedia 的环境（单元测试）始终是 false。 */
export function useMediaQuery(query: string) {
  const mq = typeof matchMedia === 'function' ? matchMedia(query) : undefined
  const matches = ref(!!mq?.matches)
  const onChange = (e: MediaQueryListEvent) => (matches.value = e.matches)
  if (mq?.addEventListener) mq.addEventListener('change', onChange)
  else mq?.addListener?.(onChange)
  onBeforeUnmount(() => {
    if (mq?.removeEventListener) mq.removeEventListener('change', onChange)
    else mq?.removeListener?.(onChange)
  })
  return matches
}

/** 手机窗口（与 styles 里的 max-width: 599px 一致）：底部标签栏 */
export const PHONE_QUERY = '(max-width: 599px)'
