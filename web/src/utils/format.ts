const UNITS = ['B', 'KB', 'MB', 'GB', 'TB', 'PB']

/** 按 1024 进位显示容量，例如 1.1 TB、892 GB。与 NAS 系统界面、restic 的显示方式一致。 */
export function formatBytes(n: number): string {
  let v = n
  let i = 0
  while (v >= 1024 && i < UNITS.length - 1) {
    v /= 1024
    i++
  }
  const digits = v >= 100 || i === 0 ? 0 : 1
  return `${v.toFixed(digits)} ${UNITS[i]}`
}

/**
 * 显示日期和时间，例如 2026-12-11 08:30。不传 timeZone 时用浏览器的时区。
 */
export function formatDateTime(at: string | Date, timeZone?: string): string {
  const d = typeof at === 'string' ? new Date(at) : at
  const parts = new Intl.DateTimeFormat('en-CA', {
    timeZone,
    year: 'numeric',
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
    hourCycle: 'h23',
  }).formatToParts(d)
  const p = (t: string) => parts.find((x) => x.type === t)?.value ?? ''
  return `${p('year')}-${p('month')}-${p('day')} ${p('hour')}:${p('minute')}`
}
