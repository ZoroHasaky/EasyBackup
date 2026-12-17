# EasyBackup

面向家庭用户的开源、自托管备份工具。在 NAS 或迷你主机上用 Docker 部署一个容器，就能在浏览器里把照片、文档等目录加密备份到对象存储、WebDAV、云盘和国内网盘，保留多个历史版本，需要时恢复。备份在本机加密后才上传，存储服务商看不到你的文件；即使 EasyBackup 所在的机器坏了，凭一份恢复凭据也能用原版 restic 把数据取回来。

## 功能

- **多种存储**：S3 兼容的对象存储（阿里云 OSS、腾讯云 COS、AWS S3、Cloudflare R2、Backblaze B2、MinIO 等）、WebDAV（坚果云、Nextcloud 等）、rclone 支持的云盘（OneDrive、Google Drive、Dropbox 等，粘贴一段配置），以及经 [OpenList](https://doc.oplist.org/) 接入的国内网盘（百度网盘、阿里云盘、115、夸克、天翼云盘等）。
- **多目标备份**：一个备份任务可以同时备份到几个地方，例如一份到对象存储、一份到网盘。某个目标不可用时，其他目标照常完成。
- **多版本**：每次备份生成一个快照，只上传变化的部分，自动去重。按“最近几个、每天、每周、每月”设置保留策略，重要的快照可以锁定，不被自动清理。
- **定时与恢复**：按计划自动备份，支持排除规则；恢复到新目录或原位置，可以在恢复后校验。
- **长期运行**：定期清理（回收空间）和校验仓库；容器重启后自动处理中断的运行和仓库里遗留的锁。
- **不被绑定**：每个仓库都是标准的 restic 仓库。导出恢复凭据后，可以脱离 EasyBackup 用原版 restic 恢复。
- **通知**：备份失败、有警告或成功时通知，支持邮件、企业微信、钉钉、飞书、Bark、Telegram、ntfy 和自定义 Webhook。
- **界面和接口**：Web 界面（浅色、深色、跟随系统，适配手机）；REST API 和 API 令牌，可以从脚本触发备份。
- **安全**：存储凭据和仓库密码在数据库里加密保存；argon2id 密码哈希、登录限速；容器去掉全部 capabilities，只加回必需的三项，源目录默认只读挂载。

首版不做快照内的文件浏览和单文件恢复、备份前后的钩子、多用户、英文界面，只备份挂载进容器的目录。

技术栈：Go 服务端 + [restic](https://restic.net/) 和 [rclone](https://rclone.org/) 引擎 + SQLite，Web 用 Vue 3 + Naive UI。镜像支持 amd64 和 arm64。

## Docker 部署

部署只需要一个 `docker-compose.yml` 文件，每个版本的 [GitHub Release](https://github.com/ZoroHasaky/EasyBackup/releases) 都附带一份，镜像版本已固定为该版本。

### 准备

- 一台装了 Docker 和 Docker Compose 的设备（NAS、迷你主机、旧电脑），x86_64 或 ARM64 都可以。群晖、威联通、飞牛等 NAS 在套件中心安装 Container Manager / Docker 即可。
- 至少一个放备份的地方：对象存储的桶和密钥、WebDAV 账号，或者网盘、云盘账号。各种存储怎么准备见 [存储接入指引](docs/user/存储接入指引.md)。
- 想好要备份 NAS 上的哪些目录。

### 1. 下载 docker-compose.yml

建一个空目录放部署文件，然后下载最新版本的 `docker-compose.yml`：

```sh
mkdir -p /volume1/docker/easybackup && cd /volume1/docker/easybackup
curl -fLO https://github.com/ZoroHasaky/EasyBackup/releases/latest/download/docker-compose.yml
```

也可以在 Release 页面下载后用 NAS 的文件管理器上传到这个目录。使用 Container Manager 等图形界面时，新建“项目”并选择这个目录即可。

### 2. 设置目录

打开 `docker-compose.yml`，在 `volumes` 里加上要备份的目录，一行一个，挂到 `/sources` 下面。**只改冒号左边的路径和 `/sources/` 后面的名称**：

```yaml
    volumes:
      - ./data:/data
      - ./cache:/cache
      - ./restore:/restore
      - /volume1/photos:/sources/photos:ro        # 加上要备份的目录
      - /volume1/documents:/sources/documents:ro
```

末尾的 `:ro` 表示只读挂载，EasyBackup 不会改动源文件。需要“恢复到原位置”的目录去掉 `:ro`。

另外三个目录默认都在 `docker-compose.yml` 所在的目录下：

| 目录 | 默认位置 | 内容 | 大小 |
|---|---|---|---|
| 程序数据 | `./data` | 数据库、主密钥、运行日志、升级前的数据库备份 | 很小 |
| 缓存 | `./cache` | restic 的本地缓存，删掉后会自动重建 | 随仓库增长，通常几百 MB 到几 GB |
| 恢复输出 | `./restore` | “恢复到新目录”时文件放在这里 | 取决于恢复的内容 |

程序数据目录不要放进被备份的目录里。需要时也可以修改 `TZ`（时区，决定定时备份的触发时刻，默认 `Asia/Shanghai`）和端口，文件中每一项都有说明。

容器以 root 运行，这样才能读到属主各不相同的源文件，所以不需要事先创建目录或修改属主。容器去掉了全部 capabilities，只加回读取文件和恢复属主、权限所需的三项。

### 3. 启动

```sh
docker compose up -d
docker compose logs -f
```

看到下面这段说明启动成功，记下初始化码，按 Ctrl+C 退出日志（容器继续运行）：

```
================================================================
EasyBackup 尚未初始化。在浏览器中打开 http://<NAS 的地址>:8810 ，输入初始化码：

    ABCD-2345

找不到这段日志时，执行 docker exec easybackup easybackup setup-code 查看。
================================================================
```

### 4. 初始化

浏览器打开 `http://<NAS 的 IP>:8810`，输入初始化码，创建管理员账号（密码至少 8 位），确认实例名。向导会列出 `/sources` 下挂载的目录以及是否只读，检查一下是不是你要备份的那些。接下来见“使用简介”。

### 国内网盘（OpenList）

要备份到百度网盘、阿里云盘、夸克等国内网盘时，`docker-compose.yml` 里带了一个可选的 OpenList 服务，平时不启动：

```sh
docker compose --profile openlist up -d
```

然后打开 `http://<NAS 的 IP>:5244`，按安装向导设置 OpenList 的管理员，挂载网盘，再建一个给 EasyBackup 用的用户（要勾上“WebDAV 读取”“WebDAV 管理”，以及文件的写入、重命名、删除权限）。具体步骤见 [存储接入指引](docs/user/存储接入指引.md)。

### 日常维护

- **升级**：下载新版本的 `docker-compose.yml`，把你改过的目录照原样改好（或者只把旧文件里 `image:` 一行的版本号改成新版本），然后执行 `docker compose pull && docker compose up -d`。数据库结构有变化时自动迁移，迁移前自动备份到程序数据目录的 `backups/` 下。升级时正在运行的备份会中断，下次运行时重新开始，已经上传的数据不会重复上传。
- **备份 EasyBackup 自己**：每个仓库的恢复凭据是找回备份的根本，**必须离线保存**。另外备份程序数据目录，可以省去重新配置。
- **忘记管理员密码**：`docker exec -it easybackup easybackup reset-password`。
- **查看版本**：`docker exec easybackup easybackup version`。
- **从外网访问**：推荐用 Tailscale、ZeroTier 等组网工具，不需要在路由器上映射端口。不建议直接把 8810 端口映射到公网，没有 HTTPS 时密码会明文传输。放在 HTTPS 反向代理后面时，把代理的 IP 或网段填到 `EASYBACKUP_TRUSTED_PROXIES`。

### 从源码构建

需要修改代码时，用仓库 `deploy` 目录中的 `compose.yaml`（配合 `.env`）从源码构建：

```sh
cd deploy
cp .env.example .env    # 按需修改目录和端口
docker compose up -d --build
```

国内网络可以在 `.env` 里设置 `GOPROXY=https://goproxy.cn,direct` 和 `ALPINE_MIRROR=mirrors.aliyun.com`。

## 使用简介

先了解几个概念：

- **存储**：备份放在哪里，例如一个桶、一个 WebDAV 账号、一个网盘。
- **仓库**：存储上的一个加密的 restic 仓库，有自己的密码。
- **备份任务**：把一些源目录按计划备份到一个或几个仓库，每次运行生成一个**快照**。

### 1. 添加存储

在“管理 · 存储”里点“添加存储”，选类型，填地址和凭据，点“测试连接”。各种存储怎么填见 [存储接入指引](docs/user/存储接入指引.md)。

### 2. 新建仓库，下载恢复凭据

在“管理 · 仓库”里点“新建仓库”，向导分四步：

1. **位置**：选存储，填仓库路径（例如 `photos`）。
2. **密码**：用自动生成的仓库密码，或者自己填一个。
3. **检查并初始化**：向导检查这个路径是新仓库还是已有的仓库，然后初始化，并做一次自检（备份、恢复、删除一个 1 MiB 的测试文件），确认写入、读取和删除都能用。
4. **恢复凭据**：输入管理员密码后下载。里面有仓库地址、仓库密码、存储的连接信息和用原版 restic 恢复的命令。**请离线保存**（打印出来或存进密码管理器），不要放在被备份的机器上。

仓库密码只保存在这台机器上。机器的数据丢了，又没有恢复凭据，备份就再也打不开。

### 3. 新建备份任务

在“备份任务”里点“新建备份任务”，向导分四步：

1. **源目录**：在 `/sources` 下勾选要备份的目录，可以加排除规则（例如 `*.tmp`、`node_modules`）。
2. **目标**：选一个或几个仓库。
3. **计划与保留**：运行时间选手动、每小时、每天、每周、每月，或者填 cron 表达式，界面上显示接下来 3 次的运行时刻；设置保留策略，例如“最近 7 个、每天 14 个、每月 12 个”。
4. **通知**：选通知渠道和事件，默认只在失败和有警告时通知。通知渠道在“管理 · 通知”里添加。

保存后点“立即运行”做第一次备份，界面上能看到实时进度。第一次要上传全部数据，之后只上传变化的部分。

### 4. 查看版本和恢复

在任务详情的“版本”里能看到每个目标上的快照，可以锁定、删除或恢复：

- **恢复到新目录**（默认）：文件恢复到 `/restore` 下的一个新目录，不影响现有文件。
- **恢复到原位置**：把文件写回 `/sources` 下原来的位置，覆盖同名文件。要求源目录不是只读挂载。

“运行记录”里有每次备份、恢复、清理、校验的结果和日志。仓库详情里可以手动清理、校验和解锁，也可以给清理和校验设计划。

### 5. 概览和系统

概览页汇总最近的备份结果、正在运行的操作，以及需要处理的提示（例如备份失败、校验失败、还没有下载恢复凭据的仓库）。“管理 · 系统”里可以改实例名、并发上限和运行记录的保留天数，查看目录占用和主密钥的来源，以及生成 API 令牌。

## 文档

| 文档 | 内容 |
|---|---|
| [存储接入指引](docs/user/存储接入指引.md) | 各种存储怎么准备、在界面上怎么填，哪些已经实测过 |
| [不经过 EasyBackup 恢复](docs/user/恢复手册.md) | EasyBackup 用不了时，凭恢复凭据和原版 restic 把数据取回来 |
| [常见问题](docs/user/常见问题.md) | 登录、部署、备份、存储、数据安全和排错 |
| [API](docs/user/API.md) | 用 API 令牌从脚本调用接口 |
| [01 需求与范围](docs/01-需求与范围.md) | 定位、功能需求、首版不做什么 |
| [02 架构与技术选型](docs/02-架构与技术选型.md) | restic 和 rclone 的集成形式、技术栈、部署形态 |
| [03 服务端设计](docs/03-服务端设计.md) | 存储、仓库、备份、调度、恢复、维护、加密、接口 |
| [04 界面设计](docs/04-界面设计.md) | 页面和界面规范 |
| [05 实施计划](docs/05-实施计划.md) | 里程碑、验收标准和进度 |
| [变更日志](CHANGELOG.md) | 各版本的改动 |

开发环境说明见 [dev/README.md](dev/README.md)。

## 许可证

[MIT](LICENSE)。镜像里带的 restic 是 BSD-2-Clause 许可，rclone 是 MIT 许可；可选的 OpenList 是 AGPL-3.0 许可，作为独立的容器运行，不打包进 EasyBackup 的镜像。
