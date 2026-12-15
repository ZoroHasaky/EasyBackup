// 断线重连的间隔：1、2、4、8 秒，之后每 15 秒一次
const DELAYS = [1, 2, 4, 8]
export const RETRY_LATER_SECONDS = 15

/** 第 attempt 次重连（从 0 开始）前等待的秒数。 */
export function retryDelay(attempt: number): number {
  return DELAYS[attempt] ?? RETRY_LATER_SECONDS
}
