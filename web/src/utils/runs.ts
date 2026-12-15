// 运行状态的显示（docs/04 §3.3）：状态标签的样式、状态点、耗时。

type Translate = (key: string, named?: Record<string, unknown>) => string

/** 运行或一次任务运行的状态，比单条运行多一个 partial（部分成功）。 */
export type AnyStatus =
  'queued' | 'running' | 'success' | 'warning' | 'partial' | 'failed' | 'cancelled' | 'interrupted'

/** 状态标签（.eb-spill）的附加类名。 */
export function spillClass(status: string): string {
  switch (status) {
    case 'success':
      return 'ok'
    case 'warning':
    case 'partial':
      return 'warn'
    case 'failed':
      return 'bad'
    case 'running':
    case 'queued':
      return 'run'
  }
  return ''
}

/** 状态点（.eb-dot）的附加类名。排队中是灰色，运行中是蓝色。 */
export function dotClass(status: string): string {
  switch (status) {
    case 'success':
      return 'success'
    case 'warning':
    case 'partial':
      return 'warning'
    case 'failed':
      return 'failed'
    case 'running':
      return 'running'
  }
  return ''
}

/** 由一组运行的状态得出整体结果，规则与服务端相同（docs/03 §4.2）。 */
export function groupStatus(statuses: string[]): AnyStatus {
  const n = (s: string) => statuses.filter((x) => x === s).length
  const all = statuses.length
  if (n('running')) return 'running'
  if (n('queued')) return 'queued'
  if (n('success') === all) return 'success'
  if (n('success') + n('warning') === all) return 'warning'
  if (n('success') + n('warning') > 0) return 'partial'
  if (n('cancelled') === all) return 'cancelled'
  if (n('interrupted') === all) return 'interrupted'
  return 'failed'
}

/** 耗时，例如“58 秒”“1 分 12 秒”“2 小时 3 分”。 */
export function formatDuration(ms: number, t: Translate): string {
  const s = Math.max(0, Math.round(ms / 1000))
  if (s < 60) return t('duration.s', { s })
  const m = Math.floor(s / 60)
  if (m < 60) return t('duration.ms', { m, s: s % 60 })
  return t('duration.hm', { h: Math.floor(m / 60), m: m % 60 })
}

/** 一条运行的耗时；还没开始时返回空串，运行中的算到 now。 */
export function runDuration(
  r: { startedAt?: string; finishedAt?: string },
  t: Translate,
  now = Date.now(),
): string {
  if (!r.startedAt) return ''
  const end = r.finishedAt ? Date.parse(r.finishedAt) : now
  return formatDuration(end - Date.parse(r.startedAt), t)
}
