# 变更日志

格式参考 [Keep a Changelog](https://keepachangelog.com/zh-CN/1.1.0/)，版本号遵循 SemVer。发布流水线（`.github/workflows/release.yml`）把对应版本的一节作为 GitHub Release 的说明。

## [未发布]

## [0.2.0] - 2026-12-20

- 以 MIT 许可证开源（LICENSE）。
- 快照可以下载成一个压缩包（ZIP 或 TAR）：任务详情的“版本”和仓库详情里，每个快照多了一个下载按钮。压缩包边从仓库读取边下载，不占用 NAS 的磁盘，解压即可得到快照里的全部文件。接口是 `GET /repositories/{id}/snapshots/{sid}/download`。

## [0.1.0] - 2026-12-17

第一个公开版本，包含 docs/01 里 P0 的全部需求：

- 备份到 S3 兼容的对象存储、WebDAV、rclone 支持的云盘（粘贴配置段）和经 OpenList 接入的国内网盘。
- 加密仓库，恢复凭据导出，不依赖 EasyBackup 也能用原版 restic 恢复。
- 备份任务：多目标、定时、排除规则、保留策略；快照锁定与删除；恢复到新目录或原位置。
- 仓库维护：清理、校验、解锁，可以定时运行。
- 通知：邮件、企业微信、钉钉、飞书、Bark、Telegram、ntfy 和自定义 Webhook。
- Web 界面（浅色、深色、跟随系统，适配手机），REST API。
- 镜像提供 amd64 和 arm64 两种架构。
