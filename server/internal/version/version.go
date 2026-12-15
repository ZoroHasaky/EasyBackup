// Package version 保存构建版本号。
package version

// Version 在发布构建时通过 -ldflags "-X easybackup/internal/version.Version=1.2.3" 写入。
var Version = "0.0.0-dev"
