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
      // 带字段名的校验错误：说明是哪一项，原因用服务端的说明（存储、仓库的表单字段多，逐个翻译不划算）
      if (typeof details.field === 'string')
        return t('errors.field', { field: details.field, message: e.message })
      return t('errors.bad_request')
    case 'storage_in_use':
      return t('errors.storage_in_use', { repositories: Number(details.repositories) || 0 })
    case 'repository_in_use':
      return t('errors.repository_in_use', { plans: Number(details.plans) || 0 })
    case 'repository_unreachable': {
      const msg = t('errors.repository_unreachable', { message: String(details.message ?? '') })
      // 服务端认出了原因（例如 WebDAV 返回 403）时，在 restic 的报错后面附上说明
      const hint = `errors.unreachableHint.${String(details.hint ?? '')}`
      return details.hint && te(hint)
        ? `${msg}

${t(hint)}`
        : msg
    }
  }
  const key = `errors.${e.code}`
  return te(key) ? t(key) : t('errors.unknown')
}
