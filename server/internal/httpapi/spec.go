package httpapi

import (
	_ "embed"
	"net/http"
)

//go:embed openapi.yaml
var openapiSpec []byte

// openapiHandler 提供接口定义，不需要登录：里面没有实例的数据，脚本和代码生成工具可以直接取（docs/05 M6-3）。
func openapiHandler(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/yaml; charset=utf-8")
	_, _ = w.Write(openapiSpec)
}
