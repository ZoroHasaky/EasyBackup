import { describe, expect, it } from 'vitest'
import { formatDuration, groupStatus } from './runs'
import { describeCron, describeRetention, parseCron, toCron } from './schedule'

const t = (key: string, named?: Record<string, unknown>) => `${key}${named ? JSON.stringify(named) : ''}`

describe('schedule', () => {
  it('round-trips the simple forms', () => {
    for (const expr of ['', '15 * * * *', '0 2 * * *', '30 4 * * 0', '0 5 1 * *']) {
      expect(toCron(parseCron(expr))).toBe(expr)
    }
    expect(parseCron('0 2 * * *').kind).toBe('daily')
    expect(parseCron('30 4 * * 7')).toMatchObject({ kind: 'weekly', weekday: 0 })
    expect(parseCron('*/15 * * * *')).toMatchObject({ kind: 'custom', cron: '*/15 * * * *' })
    expect(parseCron('0 2 31 * *').kind).toBe('custom')
    expect(parseCron('@daily').kind).toBe('custom')
  })

  it('describes', () => {
    expect(describeCron('0 2 * * *', t)).toBe('schedule.describe.daily{"time":"02:00"}')
    expect(describeCron('0 * * * *', t)).toBe('schedule.describe.hourlyOnTheHour')
    expect(describeCron('', t)).toBe('schedule.describe.manual')
    expect(describeRetention({ last: 7, daily: 0, weekly: 4 }, t)).toBe(
      'retention.short.last{"n":7}retention.sepretention.short.weekly{"n":4}',
    )
    expect(describeRetention({}, t)).toBe('retention.none')
  })
})

describe('runs', () => {
  it('group status', () => {
    expect(groupStatus(['success', 'success'])).toBe('success')
    expect(groupStatus(['success', 'warning'])).toBe('warning')
    expect(groupStatus(['success', 'failed'])).toBe('partial')
    expect(groupStatus(['failed', 'cancelled'])).toBe('failed')
    expect(groupStatus(['cancelled'])).toBe('cancelled')
    expect(groupStatus(['success', 'running'])).toBe('running')
  })
  it('durations', () => {
    expect(formatDuration(58_000, t)).toBe('duration.s{"s":58}')
    expect(formatDuration(72_000, t)).toBe('duration.ms{"m":1,"s":12}')
    expect(formatDuration(2 * 3600_000 + 180_000, t)).toBe('duration.hm{"h":2,"m":3}')
  })
})
