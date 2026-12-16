// Package httpapi 实现 api/openapi.yaml 定义的接口（docs/03 §12）。
package httpapi

//go:generate go tool oapi-codegen -config oapi-codegen.yaml ../../../api/openapi.yaml

// openapi.yaml 是接口定义的副本，嵌进二进制，在 GET /api/v1/openapi.yaml 提供（docs/05 M6-3）。
// go:embed 不能引用模块外的文件，所以由 go generate 复制过来，与 api.gen.go 一样提交，check.sh 检查两者一致。
//go:generate go run ./copyspec ../../../api/openapi.yaml openapi.yaml
