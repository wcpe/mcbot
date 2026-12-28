# mcbot Linux 容器

提供本地 OCI 归档与 CI 验证。启用[手动 GHCR 发布](../docs/releases/trusted-publishing.md#github-发布身份与可见性)后，镜像名为 `ghcr.io/wcpe/mcbot:X.Y.Z`。版本标签对应 CLI 的 `vX.Y.Z`。服务管理和流水线用 `ghcr.io/wcpe/mcbot@sha256:…` 固定多架构索引，回退时改回上次验证过的摘要。

## 构建一次

在仓库根目录准备[完整发行目录](../docs/releases/distribution.md#从源码构建)。需要本机 Linux Docker、Buildx、Bash、GNU coreutils、tar、jq 和项目要求的 Go 工具链。使用支持多架构导入的 [containerd 镜像存储](https://docs.docker.com/engine/storage/containerd/)，CI 选用 Docker 29.7.2。输出目录必须尚不存在。

```bash
bash container/build.sh dist .tmp/mcbot-image v0.0.0 "$(git rev-parse HEAD)"
cat .tmp/mcbot-image/image.json
```

这里沿用本地演练版本。用发行包时改为该版本和对应的完整提交号。脚本先校验五个平台的清单、校验和及嵌入信息，再复核 Linux 两份副本。构建上下文只有 Dockerfile 和两个原生文件。每个 `scratch` 镜像仅复制对应的 `/mcbot`，无需重新编译或在构建器中执行目标代码。

`image.json` 记录 `tag`、`revision`、多架构索引 `digest` 以及 `image.tar` 的文件摘要 `archiveSHA256`。最后一项只用于核对归档传输。请保存同一次构建的两份文件，重新打包可能产生新索引摘要。仅导入来自可信构建的归档。

## 验证和运行

以下命令在 Linux amd64 上执行。原生 ARM64 主机把 `linux/amd64` 换为 `linux/arm64`。第一次执行会导入本地归档，遇到其他同名标签会停止。第二次使用已导入的摘要，全程禁止自动拉取。

```bash
bash container/smoke.sh dist .tmp/mcbot-image linux/amd64
digest=$(jq -er .digest .tmp/mcbot-image/image.json)
bash container/smoke.sh dist "$digest" linux/amd64
ref="ghcr.io/wcpe/mcbot@$digest"
docker run --pull=never --rm --init --read-only --network none "$ref" version --json
```

检查包括架构、修订、入口、用户、只读挂载、程序逐字节比较、两次版本查询、IPC 和退出码。需要在 amd64 上辅助验证 ARM64 时，可给 `smoke.sh` 加第四个参数，传入本机静态 `qemu-aarch64` 路径。该模式只读挂载模拟器，日志标记为模拟。CI 的 Linux 运行器各自原生执行，不传模拟器。

默认入口为 `/mcbot -ipc`，传入参数会替换 `-ipc`。保留 `-i` 并关闭 TTY，标准输入和标准输出传逐行 JSON，诊断走标准错误。以下示例不连接游戏服务器。

```bash
mkdir -p .tmp/mcbot-config
printf '%s\n' '{"cmd":"ping"}' '{"cmd":"quit"}' |
  docker run --pull=never --rm --init -i --network none --read-only \
    --cap-drop ALL --security-opt no-new-privileges \
    --mount "type=bind,src=$PWD/.tmp/mcbot-config,dst=/etc/mcbot,readonly" "$ref"
```

- 预期依次输出 `ready`、`pong`，`quit` 正常退出为 0。普通 CLI 连接失败为 1，参数错误为 2。用 [`--init`](https://docs.docker.com/reference/cli/docker/container/run/#init) 转发信号并回收子进程。验收保持输入开启，发送 SIGTERM 后须在 5 秒内退出，状态为 143。正常收尾优先发 `quit`。
- 运行用户为 `65532:65532`。`/etc/mcbot` 是只读挂载约定，文件需对该用户可读。当前 CLI 不会自动加载配置文件。由编排器传参、注入运行时环境或发送 IPC。需要 `-metrics` 时另挂可写目录，配置、凭据与结果均不进入镜像。
- 真实连接时移除 `--network none` 并配置可达的服务地址。镜像没有 shell 或系统证书库。需要 HTTPS 时只读挂载可信 CA 文件并传入 `-e SSL_CERT_FILE=/etc/mcbot/ca-certificates.crt`。

## GHCR 启用后的复验

普通 CI 只读。发布工作流用 ORAS 按原索引摘要复制两个架构。构建阶段固定时间，GitHub 另为索引签发[来源证明和物料清单](../docs/releases/trusted-publishing.md#核验-github-来源和物料)。镜像的 `org.opencontainers.image.source` 指向 `wcpe/mcbot`。正式启用时按 [GitHub 容器注册表权限](https://docs.github.com/en/packages/working-with-a-github-packages-registry/working-with-the-container-registry)核对已有包的归属与仓库写权限。仅专用发布作业使用关联仓库的 `GITHUB_TOKEN` 和 `contents: read`、`packages: write`。公开镜像可匿名拉取，私有镜像需另有读取权限。

在干净的原生运行器上准备已核验的对应发行文件。`digest` 须取自正式发布记录。在两个 Linux 平台分别执行以下命令，逐一保留平台、索引摘要、版本、修订和信号耗时。只有从注册表实际拉取并通过的结果才能记为发布后验证。

```bash
target=linux/amd64
docker pull --platform "$target" "ghcr.io/wcpe/mcbot@${digest:?请先设置正式发布的索引摘要}"
bash container/smoke.sh dist "$digest" "$target"
```
