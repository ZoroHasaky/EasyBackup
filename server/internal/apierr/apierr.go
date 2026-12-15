// Package apierr 定义接口的统一错误（docs/03 §12）。
//
// 业务代码返回 *Error，HTTP 层把它写成
//
//	{"error": {"code": "...", "message": "...", "details": {...}}}
//
// 客户端按 code 显示本地化文案，不直接显示 message，所以 message 用英文写给开发者看。
// 新增错误码时同时更新 api/openapi.yaml 中 ErrorBody.code 的说明和两端的文案。
package apierr

import (
	"errors"
	"net/http"
)

// 通用错误码。各模块的业务错误码在各自的包中定义。
const (
	CodeBadRequest       = "bad_request"
	CodeUnauthorized     = "unauthorized"
	CodeForbidden        = "forbidden"
	CodeNotFound         = "not_found"
	CodeMethodNotAllowed = "method_not_allowed"
	CodeConflict         = "conflict"
	CodePayloadTooLarge  = "payload_too_large"
	CodeUnsupportedMedia = "unsupported_media_type"
	CodeRateLimited      = "rate_limited"
	CodeInternal         = "internal"
	CodeSetupRequired    = "setup_required"
)

type Error struct {
	Status  int
	Code    string
	Message string
	Details map[string]any
	// Err 是内部原因，只写日志，不返回给客户端
	Err error
}

func (e *Error) Error() string {
	if e.Err != nil {
		return e.Code + ": " + e.Message + ": " + e.Err.Error()
	}
	return e.Code + ": " + e.Message
}

func (e *Error) Unwrap() error { return e.Err }

// New 创建错误。status 是 HTTP 状态码。
func New(status int, code, message string) *Error {
	return &Error{Status: status, Code: code, Message: message}
}

// WithDetails 返回带附加信息的副本，例如 {"field": "username"}。
func (e *Error) WithDetails(details map[string]any) *Error {
	c := *e
	c.Details = details
	return &c
}

func BadRequest(message string) *Error { return New(http.StatusBadRequest, CodeBadRequest, message) }
func NotFound(message string) *Error   { return New(http.StatusNotFound, CodeNotFound, message) }
func Conflict(message string) *Error   { return New(http.StatusConflict, CodeConflict, message) }

// Internal 包装未预期的错误。原因只写日志，客户端只看到 internal。
func Internal(err error) *Error {
	return &Error{Status: http.StatusInternalServerError, Code: CodeInternal, Message: "internal server error", Err: err}
}

// From 把任意错误转换为 *Error：已经是 *Error 的原样返回，其余视为内部错误。
func From(err error) *Error {
	var e *Error
	if errors.As(err, &e) {
		return e
	}
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		return &Error{Status: http.StatusRequestEntityTooLarge, Code: CodePayloadTooLarge, Message: "request body too large", Err: err}
	}
	return Internal(err)
}
