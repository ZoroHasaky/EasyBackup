// cron 表达式与界面上的“每小时 / 每天 / 每周 / 每月 / 自定义”之间的转换（docs/04 §2.5 第 3 步）。
// 只认这几种简单的形式，其余的都当作自定义，原样显示表达式。

export type ScheduleKind = 'manual' | 'hourly' | 'daily' | 'weekly' | 'monthly' | 'custom'

export interface Schedule {
  kind: ScheduleKind
  /** hourly 只用 minute */
  minute: number
  hour: number
  /** 0 是周日，与 cron 相同 */
  weekday: number
  /** 每月的第几天，1～28 */
  day: number
  /** 自定义时的表达式 */
  cron: string
}

export const defaultSchedule = (): Schedule => ({
  kind: 'daily',
  minute: 0,
  hour: 2,
  weekday: 0,
  day: 1,
  cron: '',
})

const num = (s: string, lo: number, hi: number): number | undefined => {
  if (!/^\d{1,2}$/.test(s)) return undefined
  const n = Number(s)
  return n >= lo && n <= hi ? n : undefined
}

/** 解析 cron 表达式，认不出的简单形式时 kind 是 custom。空串是 manual。 */
export function parseCron(expr: string): Schedule {
  const s = defaultSchedule()
  const cron = expr.trim()
  if (!cron) return { ...s, kind: 'manual' }
  const f = cron.split(/\s+/)
  if (f.length === 5) {
    const [mi, ho, dom, mon, dow] = f as [string, string, string, string, string]
    const minute = num(mi, 0, 59)
    const hour = num(ho, 0, 23)
    if (minute !== undefined && ho === '*' && dom === '*' && mon === '*' && dow === '*')
      return { ...s, kind: 'hourly', minute }
    if (minute !== undefined && hour !== undefined && mon === '*') {
      if (dom === '*' && dow === '*') return { ...s, kind: 'daily', minute, hour }
      const wd = dow === '7' ? 0 : num(dow, 0, 6)
      if (dom === '*' && wd !== undefined) return { ...s, kind: 'weekly', minute, hour, weekday: wd }
      const day = num(dom, 1, 28)
      if (day !== undefined && dow === '*') return { ...s, kind: 'monthly', minute, hour, day }
    }
  }
  return { ...s, kind: 'custom', cron }
}

/** 生成 cron 表达式。manual 是空串。 */
export function toCron(s: Schedule): string {
  switch (s.kind) {
    case 'manual':
      return ''
    case 'hourly':
      return `${s.minute} * * * *`
    case 'daily':
      return `${s.minute} ${s.hour} * * *`
    case 'weekly':
      return `${s.minute} ${s.hour} * * ${s.weekday}`
    case 'monthly':
      return `${s.minute} ${s.hour} ${s.day} * *`
    case 'custom':
      return s.cron.trim()
  }
}

type Translate = (key: string, named?: Record<string, unknown>) => string

const pad = (n: number) => String(n).padStart(2, '0')

/** “每天 02:00”这样的说明。 */
export function describeCron(expr: string, t: Translate): string {
  const s = parseCron(expr)
  const time = `${pad(s.hour)}:${pad(s.minute)}`
  switch (s.kind) {
    case 'manual':
      return t('schedule.describe.manual')
    case 'hourly':
      return s.minute === 0
        ? t('schedule.describe.hourlyOnTheHour')
        : t('schedule.describe.hourly', { minute: pad(s.minute) })
    case 'daily':
      return t('schedule.describe.daily', { time })
    case 'weekly':
      return t('schedule.describe.weekly', { day: t(`schedule.weekdays.${s.weekday}`), time })
    case 'monthly':
      return t('schedule.describe.monthly', { day: s.day, time })
    case 'custom':
      return t('schedule.describe.custom', { cron: s.cron })
  }
}

/** 保留策略的说明，例如“最近 7 个、每天 7 个、每周 4 个”。全部为 0 时是“不清理旧版本”。 */
export function describeRetention(
  k: { last?: number; hourly?: number; daily?: number; weekly?: number; monthly?: number; yearly?: number },
  t: Translate,
): string {
  const parts = (['last', 'hourly', 'daily', 'weekly', 'monthly', 'yearly'] as const)
    .filter((key) => (k[key] ?? 0) > 0)
    .map((key) => t(`retention.short.${key}`, { n: k[key] }))
  return parts.length ? parts.join(t('retention.sep')) : t('retention.none')
}
