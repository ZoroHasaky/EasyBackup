# syntax=docker/dockerfile:1
# EasyBackup 镜像（docs/02 §4.5、§6）。在仓库根目录构建：
#   docker build -f deploy/Dockerfile -t easybackup:local .
#
# 三段构建：web 打包前端，server 编译 Go，engines 下载固定版本的 restic、rclone 并校验 SHA-256。
# 多架构（docs/02 §6、docs/05 M6-1）：docker buildx build --platform linux/amd64,linux/arm64 …
# 前三段在构建机的架构上运行（--platform=$BUILDPLATFORM），Go 交叉编译、引擎按 TARGETARCH 下载，
# 只有运行阶段的 apk add 要在目标架构下执行（构建 arm64 时经 QEMU）。
# 运行阶段只从前面的阶段 COPY，不直接从构建目录 COPY：fnOS 等 NAS 上的文件带 POSIX ACL，会被带进镜像（docs/05 §2.4）。

FROM --platform=$BUILDPLATFORM node:24-alpine AS web
WORKDIR /src/web
RUN corepack enable
COPY web/package.json web/pnpm-lock.yaml ./
RUN pnpm install --frozen-lockfile
COPY web ./
# vite 的输出目录是 ../server/internal/webui/dist
RUN mkdir -p /src/server/internal/webui/dist && pnpm build

FROM --platform=$BUILDPLATFORM golang:1.27-alpine AS server
# 国内构建时用 --build-arg GOPROXY=https://goproxy.cn,direct
ARG GOPROXY=https://proxy.golang.org,direct
WORKDIR /src/server
COPY server/go.mod server/go.sum ./
RUN go mod download
COPY server ./
COPY --from=web /src/server/internal/webui/dist ./internal/webui/dist
ARG VERSION=0.0.0-dev
ARG TARGETOS TARGETARCH
RUN CGO_ENABLED=0 GOOS=${TARGETOS:-linux} GOARCH=${TARGETARCH:-amd64} go build -trimpath -ldflags "-s -w -X easybackup/internal/version.Version=${VERSION}" \
    -o /out/easybackup ./cmd/easybackup

# restic、rclone 固定版本。升级时改版本号和下面的 SHA-256（取自官方发布页的 SHA256SUMS），
# 单独提交，并跑完解析测试和集成测试（docs/02 §3、§4.5）。
# rclone 从 GitHub 的发布页下载：与 downloads.rclone.org 是同一个文件（SHA-256 相同），fn 上连后者经常中途断开。
# 下载和解压只用 alpine 自带的 busybox（wget、unzip、bunzip2），不 apk add：Alpine 的软件源在 fn 上时常连不上。
# 国内构建时可以用 --build-arg ALPINE_MIRROR=mirrors.aliyun.com 换运行阶段 apk 的源
FROM --platform=$BUILDPLATFORM alpine:3.23 AS engines
ARG TARGETARCH
ARG RESTIC_VERSION=0.20.0
ARG RCLONE_VERSION=1.76.1
WORKDIR /tmp/e
RUN set -eux; \
    case "${TARGETARCH:-amd64}" in \
      amd64) restic_sha=0ccd9fa7885074a24603b051e01bf9bd8b5e45d6a1791e9d9887e9e9372107f7; \
             rclone_sha=76e009a1d5d9325eeec3f9e0f6140c48f7b06a8cc66cec4d8ce8f1024ffa6c31 ;; \
      arm64) restic_sha=1188daded239bccb5952a01d2ad33e77a0d3dc34f9d9fc1e7fdda618d44938ef; \
             rclone_sha=3eef4b7ed3f71f9d8c37ab63939caafb35f61441819bb91c53b4ce5c1181c698 ;; \
      *) echo "unsupported arch ${TARGETARCH}"; exit 1 ;; \
    esac; \
    arch="${TARGETARCH:-amd64}"; \
    mkdir -p /out; \
    get() { for i in 1 2 3 4 5; do wget -q -O "$1" "$2" && return 0; echo "retry $i: $2"; sleep 3; done; return 1; }; \
    get restic.bz2 "https://github.com/restic/restic/releases/download/v${RESTIC_VERSION}/restic_${RESTIC_VERSION}_linux_${arch}.bz2"; \
    echo "${restic_sha}  restic.bz2" | sha256sum -c -; \
    bunzip2 restic.bz2; install -m 0755 restic /out/restic; \
    get rclone.zip "https://github.com/rclone/rclone/releases/download/v${RCLONE_VERSION}/rclone-v${RCLONE_VERSION}-linux-${arch}.zip"; \
    echo "${rclone_sha}  rclone.zip" | sha256sum -c -; \
    unzip -q rclone.zip; install -m 0755 "rclone-v${RCLONE_VERSION}-linux-${arch}/rclone" /out/rclone

FROM alpine:3.23 AS runtime
ARG ALPINE_MIRROR=
RUN if [ -n "$ALPINE_MIRROR" ]; then sed -i "s#dl-cdn.alpinelinux.org#$ALPINE_MIRROR#g" /etc/apk/repositories; fi
# tini 做 1 号进程，把停止信号转给 easybackup，restic 有时间释放仓库锁（docs/02 §6）
# apk upgrade：基础镜像发布之后修复的系统包（busybox、openssl 等）也装上，发布流水线的 Trivy 扫描按它们判断。
# 构建缓存会留住上一次 upgrade 的结果，发布流水线对 runtime 这一段不用缓存（release.yml 的 no-cache-filters）
RUN for i in 1 2 3 4 5; do apk upgrade --no-cache && apk add --no-cache tini ca-certificates tzdata && exit 0; sleep 5; done; exit 1
COPY --from=engines /out/restic /usr/local/bin/restic
COPY --from=engines /out/rclone /usr/local/bin/rclone
COPY --from=server /out/easybackup /usr/local/bin/easybackup
ENV EASYBACKUP_DATA_DIR=/data \
    EASYBACKUP_CACHE_DIR=/cache \
    EASYBACKUP_SOURCE_ROOT=/sources \
    EASYBACKUP_RESTORE_ROOT=/restore \
    RESTIC_CACHE_DIR=/cache/restic
RUN mkdir -p /data /cache /sources /restore
VOLUME ["/data", "/cache"]
EXPOSE 8810/tcp
HEALTHCHECK --interval=30s --timeout=5s --start-period=20s CMD ["easybackup", "healthcheck"]
ENTRYPOINT ["/sbin/tini", "--", "easybackup"]
CMD ["serve"]
