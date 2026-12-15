import type { ApiError } from './client'

type Translate = (key: string, named?: Record<string, unknown>) => string
type HasKey = (key: string) => boolean

/**
 * 按错误码显示本地化文案，不直接显示 message（docs/03 §12）。没有对应文案的错误码显示通用提示。
 */
export function errorMessage(e: ApiError, t: Translate, te: HasKey): string {
  const details = e.details ?? {}
  switch (e.code) {
    case 'rate_limited': {
      const secs = Number(details.retryAfterSeconds) || 60
      return t('errors.rate_limited', { minutes: Math.max(1, Math.ceil(secs / 60)) })
    }
    case 'setup_code_invalid':
      return t('errors.setup_code_invalid', { remaining: Number(details.remainingAttempts) || 0 })
    case 'weak_password': {
      const key = `errors.weak_password.${String(details.reason)}`
      return te(key) ? t(key) : t('errors.weak_password.common')
    }
    case 'bad_request':
      if (details.field === 'instanceName') return t('errors.instance_name')
      return t('errors.bad_request')
  }
  const key = `errors.${e.code}`
  return te(key) ? t(key) : t('errors.unknown')
}
