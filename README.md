# EasyBackup

面向家庭 NAS 的自托管备份。把 NAS 上的目录加密备份到对象存储、WebDAV、云盘和国内网盘，保留多个版本，随时恢复。

- 引擎是 [restic](https://restic.net/) 和 [rclone](https://rclone.org/)。备份在客户端加密，存储端只能看到密文。
- 不依赖 EasyBackup 也能恢复：每个仓库可以导出一份恢复凭据，凭它和原版 restic 就能把数据取回来。
- 一个备份任务可以同时备份到多个目标，例如一份到对象存储、一份到网盘。
- 定时备份、保留策略、恢复到新目录或原位置、定期清理和校验，失败时发通知（邮件、企业微信、钉钉、飞书、Bark、Telegram、ntfy、Webhook）。
- Web 界面，适配手机；REST API，可以用令牌从脚本调用。
- 镜像支持 amd64 和 arm64。

## 快速开始

需要 Docker 和 Docker Compose（群晖、威联通、飞牛、Unraid 等 NAS 的 Docker 套件都可以）。

1. 建一个空目录（例如 `/volume1/docker/easybackup`），从 [Releases](https://github.com/ZoroHasaky/EasyBackup/releases) 下载 `docker-compose.yml` 放进去。
2. 打开 `docker-compose.yml`，在 `volumes` 里加上要备份的目录，一行一个，挂到 `/sources` 下面：

   ```yaml
   volumes:
     - ./data:/data
     - ./cache:/cache
     - ./restore:/restore
     - /volume1/photos:/sources/photos:ro
     - /volume1/documents:/sources/documents:ro
   ```

   末尾的 `:ro` 表示只读，EasyBackup 不会改动源文件。需要“恢复到原位置”的目录去掉 `:ro`。
3. 启动：

   ```bash
   docker compose up -d
   ```

4. 打开 `http://<NAS 的地址>:8810`。第一次打开时要输入初始化码，用下面的命令查看：

   ```bash
   docker exec easybackup easybackup setup-code
   ```

   然后设置管理员的用户名和密码。
5. 在“管理 · 存储”里添加一个存储，点“测试连接”。各种存储怎么填见[存储接入指引](docs/user/存储接入指引.md)。
6. 在“管理 · 仓库”里新建仓库：选存储，填仓库路径，向导会检查并初始化，再做一次自检（备份、恢复、删除一个 1 MiB 的测试文件）。
7. **下载恢复凭据**，离线保存（打印出来或存进密码管理器）。没有它，EasyBackup 所在的机器坏掉后就无法恢复。
8. 在“备份任务”里新建任务：选源目录、目标仓库、计划和保留策略。保存后点“立即运行”做第一次备份。

## 要保管好的东西

| 东西 | 丢了会怎样 |
|---|---|
| 每个仓库的恢复凭据 | 和数据目录一起丢失时，备份再也打不开。**必须离线保存** |
| 数据目录（`./data`） | 只丢它时，用恢复凭据仍然能恢复数据；重新部署后要重新添加存储、连接仓库、建任务 |
| 缓存目录（`./cache`） | 没有影响，会自动重建 |

数据目录不要放进被备份的目录里，也不要只存在一块硬盘上。

## 文档

- [存储接入指引](docs/user/存储接入指引.md)：对象存储、WebDAV、OpenList（国内网盘）、OneDrive、Google Drive、Dropbox 等怎么接入，以及哪些已经实测过。
- [不经过 EasyBackup 恢复](docs/user/恢复手册.md)：EasyBackup 用不了时，凭恢复凭据和原版 restic 把数据取回来。
- [常见问题](docs/user/常见问题.md)：忘记密码、升级、反向代理、权限、排错。
- [API](docs/user/API.md)：用 API 令牌从脚本调用接口。
- [变更日志](CHANGELOG.md)

设计和开发文档在 `docs/`（01 需求与范围、02 架构与技术选型、03 服务端设计、04 界面设计、05 实施计划），开发环境见 [dev/README.md](dev/README.md)。

## 升级

```bash
docker compose pull
docker compose up -d
```

数据库结构有变化时，EasyBackup 会先把数据库备份到 `./data/backups/`，保留最近 3 份。不支持降级。升级时正在运行的备份会被中断，记录显示“已中断”，下次运行会重新开始（已经上传的数据不会重复上传）。

## 从源码构建

```bash
cd deploy
cp .env.example .env    # 按需修改目录和端口
docker compose up -d --build
```

国内网络可以在 `.env` 里设置 `GOPROXY=https://goproxy.cn,direct` 和 `ALPINE_MIRROR=mirrors.aliyun.com`。

## 许可证

[MIT](LICENSE)。镜像里带的 restic 是 BSD-2-Clause，rclone 是 MIT；可选的 OpenList 是 AGPL-3.0，作为独立的容器运行，不打包进 EasyBackup 的镜像。
