import createClient, { type Middleware } from 'openapi-fetch'
import type { components, paths } from './schema'

export type ApiError = components['schemas']['ErrorBody']

/** 接口地址前缀。EventSource 自己发请求，只能把地址交给它。 */
export const API_BASE = '/api/v1'

const SAFE_METHODS = new Set(['GET', 'HEAD', 'OPTIONS'])

// 修改类请求必须带 Content-Type: application/json，没有请求体的也一样（docs/03 §9 防跨站请求）。
// openapi-fetch 只在有请求体时才设置这个头。
const jsonContentType: Middleware = {
  onRequest({ request }) {
    if (SAFE_METHODS.has(request.method) || request.headers.has('Content-Type')) return undefined
    request.headers.set('Content-Type', 'application/json')
    return request
  },
}

// 会话过期（任一接口返回 401）时通知应用回到登录页。登录接口本身的 401 是“密码错误”，不算。
let onUnauthorized: (() => void) | undefined
export function setUnauthorizedHandler(fn: (() => void) | undefined) {
  onUnauthorized = fn
}

const sessionExpiry: Middleware = {
  onResponse({ response, schemaPath }) {
    if (response.status === 401 && schemaPath !== '/auth/login') onUnauthorized?.()
    return undefined
  },
}

// 只通过生成的类型调用接口，不手写请求路径（docs/02 §4.4）。
// 使用绝对地址：fetch 的 Request 构造在测试环境（Node）中不接受相对路径。
// fetch 在调用时再取，测试里可以替换全局 fetch。
export const api = createClient<paths>({
  baseUrl: `${location.origin}${API_BASE}`,
  fetch: (req) => globalThis.fetch(req),
})
api.use(jsonContentType, sessionExpiry)

/**
 * 把接口返回的错误体、已经转换过的错误或 fetch 抛出的异常统一成 ApiError。
 * 网络错误（fetch 抛出异常）的 code 为 network。
 * 用法：const { data, error } = await api.POST(...)；if (error || !data) throw toApiError(error)
 */
export function toApiError(e: unknown): ApiError {
  if (e && typeof e === 'object') {
    // 接口返回的错误体：{ error: { code, message } }
    const body = (e as { error?: ApiError }).error
    if (body && typeof body.code === 'string') return body
    // 已经转换过的 ApiError
    if (typeof (e as ApiError).code === 'string') return e as ApiError
  }
  return { code: 'network', message: String(e) }
}
