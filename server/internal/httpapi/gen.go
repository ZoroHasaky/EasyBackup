// Package httpapi 实现 api/openapi.yaml 定义的接口（docs/03 §12）。
package httpapi

//go:generate go tool oapi-codegen -config oapi-codegen.yaml ../../../api/openapi.yaml
