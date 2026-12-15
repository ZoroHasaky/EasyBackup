package repository

import (
	"fmt"
	"strings"

	"easybackup/internal/storage"
)

// Kit 是恢复凭据的内容（docs/03 §3.4）：足够在没有 EasyBackup 的情况下用原版 restic 恢复数据。
type Kit struct {
	InstanceName string
	RepoName     string
	RepoURL      string
	Password     string
	Storage      *storage.Storage
	// RcloneConf 是 rclone 类存储的配置段（[eb] 一段，密码已是 obscure 格式），s3 类型为空
	RcloneConf    string
	ResticVersion string
	RcloneVersion string
	GeneratedAt   string
}

// Text 生成恢复凭据的纯文本。s3 类型写出 Endpoint、密钥等；其余类型写出一段可以直接保存成 rclone.conf 的配置。
func (k Kit) Text() string {
	var b strings.Builder
	w := func(format string, args ...any) { fmt.Fprintf(&b, format+"\n", args...) }
	st := k.Storage
	w("EasyBackup 恢复凭据")
	w("==================")
	w("")
	w("这份文件里有仓库的密码和存储的密钥，任何人拿到它都能读取你的备份。请离线保存（例如打印出来，或存进密码管理器），不要放在被备份的机器上。")
	w("")
	w("实例：%s", k.InstanceName)
	w("仓库：%s", k.RepoName)
	w("生成时间：%s", k.GeneratedAt)
	w("生成时使用的版本：%s，%s", k.ResticVersion, k.RcloneVersion)
	w("")
	w("仓库地址：%s", k.RepoURL)
	w("仓库密码：%s", k.Password)
	w("")
	w("存储连接信息")
	w("------------")
	switch st.Type {
	case storage.TypeS3:
		w("类型：S3 兼容对象存储")
		w("Endpoint：%s", st.Config.Endpoint)
		if st.Config.Region != "" {
			w("Region：%s", st.Config.Region)
		}
		w("Bucket：%s", st.Config.Bucket)
		w("Access Key：%s", st.Config.AccessKey)
		w("Secret Key：%s", st.Secret.SecretKey)
		w("寻址方式（s3.bucket-lookup）：%s", st.Config.BucketLookup)
		w("")
		w("不经过 EasyBackup 恢复")
		w("--------------------")
		w("1. 安装 restic：https://restic.readthedocs.io/en/stable/020_installation.html")
		w("2. 在命令行里执行（Windows PowerShell 把 export 换成 $env:名称=\"值\"）：")
		w("")
		w("   export AWS_ACCESS_KEY_ID='%s'", st.Config.AccessKey)
		w("   export AWS_SECRET_ACCESS_KEY='%s'", st.Secret.SecretKey)
		w("   export RESTIC_REPOSITORY='%s'", k.RepoURL)
		w("   export RESTIC_PASSWORD='%s'", k.Password)
		opts := fmt.Sprintf("-o s3.bucket-lookup=%s", st.Config.BucketLookup)
		if st.Config.Region != "" {
			opts += fmt.Sprintf(" -o s3.region=%s", st.Config.Region)
		}
		w("   restic %s snapshots", opts)
		w("   restic %s restore latest --target ./restored", opts)
	default:
		w("类型：%s（经 rclone 访问）", typeName(st))
		w("")
		w("把下面这一段保存成 rclone.conf（rclone 的配置文件）：")
		w("")
		for _, line := range strings.Split(strings.TrimRight(k.RcloneConf, "\n"), "\n") {
			w("    %s", line)
		}
		w("")
		w("不经过 EasyBackup 恢复")
		w("--------------------")
		w("1. 安装 restic 和 rclone：https://restic.readthedocs.io/en/stable/020_installation.html 、https://rclone.org/install/")
		w("2. 在 rclone.conf 所在的目录执行（Windows PowerShell 把 export 换成 $env:名称=\"值\"）：")
		w("")
		w("   export RCLONE_CONFIG=./rclone.conf")
		w("   export RESTIC_REPOSITORY='%s'", k.RepoURL)
		w("   export RESTIC_PASSWORD='%s'", k.Password)
		w("   restic snapshots")
		w("   restic restore latest --target ./restored")
	}
	w("")
	w("snapshots 列出全部快照；restore 后面的 latest 可以换成某个快照的 ID，只恢复那个版本。")
	w("备份数据只取决于仓库密码：EasyBackup 的数据目录丢了，凭这份文件仍然能恢复（docs/03 §8.4）。")
	return b.String()
}

func typeName(st *storage.Storage) string {
	switch st.Type {
	case storage.TypeWebDAV:
		return "WebDAV"
	case storage.TypeOpenList:
		return "OpenList（WebDAV）"
	default:
		return "rclone · " + st.Config.RcloneType
	}
}
