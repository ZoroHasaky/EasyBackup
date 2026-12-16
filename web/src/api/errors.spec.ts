import { describe, expect, it } from 'vitest'
import { createAppI18n } from '@/i18n'
import type { ApiError } from './client'
import { errorMessage } from './errors'

const { global: i18n } = createAppI18n()
const t = i18n.t as (key: string, named?: Record<string, unknown>) => string
const te = i18n.te as (key: string) => boolean
const err = (code: string, details?: Record<string, unknown>) =>
  ({ code, message: code, status: 400, details }) as ApiError

describe('errorMessage', () => {
  it('adds the hint the server recognised to an unreachable repository', () => {
    const msg = errorMessage(
      err('repository_unreachable', { message: 'Fatal: Mkdir: 403 Forbidden', hint: 'openlist_forbidden' }),
      t,
      te,
    )
    expect(msg).toContain('连不上仓库：Fatal: Mkdir: 403 Forbidden')
    expect(msg).toContain('WebDAV 管理')
    // 没有提示或提示不认识时只显示报错
    expect(errorMessage(err('repository_unreachable', { message: 'x', hint: 'nope' }), t, te)).toBe(
      '连不上仓库：x',
    )
    expect(errorMessage(err('repository_unreachable', { message: 'x' }), t, te)).toBe('连不上仓库：x')
  })
})
