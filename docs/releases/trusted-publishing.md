---
slug: /publishing
sidebar_label: 可信发布
sidebar_position: 2
---

# 手动可信发布

维护者在 [release.yml](../../.github/workflows/release.yml) 中从 `main` 选择渠道。默认只预演，包渠道默认关闭。合并和 PR 检查没有包写权限或 OIDC 身份。[版本选择与恢复](distribution.md#手动发布与恢复)沿用 Go 标签和 GitHub Release 的规则。

## 公共 npm 首次接入

在 [`@wcpe/mcbot` 的设置](https://www.npmjs.com/package/@wcpe/mcbot/access) 配置一次 GitHub Actions。平台后缀属于版本号。无需给安装目录中的五个别名建包或授权。历史独立平台包的权限不适用于入口，新工作流也不会更新或删除这些包。

1. 确认维护者对 `@wcpe` 有写权限，再检查 `@wcpe/mcbot` 的归属与可见性。404 也可能表示无读取权限。[npm trust](https://docs.npmjs.com/cli/v11/commands/npm-trust/) 要求包已经存在。若尚未建包，可参考 [npm 首次暂存流程](https://docs.npmjs.com/staged-publishing/)在独立目录暂存经复核的真实候选。npm 会公开 `0.0.0-stage` 占位版本，待审批内容仍未正式发布。此操作涉及公开登记，需单独确认。先在 npm 上确认包可管理、暂存队列和标签状态，再配置可信发布。不要占用本次 CI 要签发的目标版本，也不要把建包步骤放进 PR 或发布工作流。
2. 在 [GitHub 环境](https://github.com/wcpe/mcbot/settings/environments) 确认 `release` 只允许分支 `main`。如需人工确认，增加必要审核人并确保有可批准的维护者。不要设置 npm 密钥。
3. 在 `@wcpe/mcbot` 的 Settings → Trusted publishing 中选择 GitHub Actions。所有者填 `wcpe`，仓库填 `mcbot`，文件名填 `release.yml`，环境填 `release`。大小写必须一致。勾选允许直接 `npm publish`，仅允许暂存无法完成此流程。无需授予单独的 dist-tag 管理权限。也可用支持该命令的 CLI 执行 `npm trust github @wcpe/mcbot --repository wcpe/mcbot --file release.yml --environment release --allow-publish`。
4. [npm 可信发布规则](https://docs.npmjs.com/trusted-publishers/)要求新绑定在两天内首次成功发布。临近正式发布再绑定。过期后删除并重新配置。验证成功后建议启用强制双因素认证并禁止传统发布令牌。

## 预演、发布与验签

- 勾选公共 npm 后先选 `preview`，检查包归属、版本冲突和已有包的证明。预演不申请发布身份，无法证明 npm 后台绑定正确。若预演的是已有的人工建包版本，会因缺少对应证明而失败。
- 选择 `publish` 时，主线提交、已验证清单和 GitHub Release 标签必须一致。GitHub 托管 Linux 运行器使用 Node.js 24.24.0 及其自带 npm 11。仅公共源写入任务使用 `release` 环境与 `id-token: write`。交互式配置、用户 npmrc 和备用令牌不会传给发布命令。npm 要求公共包与公开仓库才能生成此类来源证明。
- 从 `@wcpe/mcbot` 的一份版本表预检[全部六个版本](distribution.md#npm-cli)。五个 `X.Y.Z-<os>-<cpu>` 版本分别使用 `platform-<os>-<cpu>` 标签。平台发布期间 `latest` 应保持原值，发生变化时先检查注册表。工作流用精确别名将不同平台的文件安装到隔离目录，逐个检查锁文件、源地址与 SHA-512。此时关闭安装脚本，不运行其他平台的文件。通过 [npm audit signatures](https://docs.npmjs.com/cli/v11/commands/npm-audit/) 校验签名后，逐一核对证书身份、声明中的工作流、仓库、提交和 tarball 摘要，全部成功、再次核对版本表后才发布 `X.Y.Z` 入口并更新 `latest`。无写权限的消费任务再复核全套，在新目录正常安装主包和本机依赖，核对锁文件、版本、mcproto 和 IPC。工作流摘要记录版本、清单、包摘要及对应证明的运行链接。
- 发布失败时保留既有内容。若已产生标签，在同一提交选择 `resume`、对应原标签和渠道。只补缺失版本，不覆盖冲突内容，不自动重发失败的写请求。恢复和发布入口前会再次核对已有平台版本的标签。若标签缺失或指向其他版本，先等待注册表同步并确认归属，工作流不会强行改写标签。npm provenance 和 GHCR 来源证明绑定工作流触发提交，主线推进后不能用新提交为旧版本补签。历史 GitHub Release 可单独恢复，GitHub Packages 也可以在只勾选该渠道时补齐同一版本归档。旧版本不能通过该流程补发 npm provenance 或 GHCR 证明。

### 公共 npm 同步较慢时

公共 npm 写入任务最多运行 180 分钟。五个平台和入口分别上传，每次上传成功后最多等待 20 分钟，直到版本和对应标签都可见。轮询间隔从 2 秒逐步增至 30 秒。等待期间每分钟记录一次进度，遇到临时限流或读取超时只会重新查询。GitHub Packages 的版本和标签等待仍为 3 分钟。

如果 npm 已显示版本但下载返回 `E404` 或 `ETARGET`，每次安装最多再等待 4 分钟。独立验收任务最多运行 25 分钟，包含验签安装和本机安装。权限、归档冲突或签名错误会立即中止。若等待耗尽，先查看版本表、平台标签及 `latest`，确认状态稳定后按上文恢复同一标签。不要删除已上传的版本或手工移动标签。

### 仅恢复历史 GitHub Packages

先核对已有标签、目标提交、发行清单和平台摘要。在 `main` 手动选择 `mode=resume`，将 `version` 设为原标签（含 `v`），只勾选 `github_packages`，保持 `npm` 和 `ghcr` 关闭。核对工作流摘要中的历史版本和提交，再从 [GitHub Packages](distribution.md#github-packages) 安装固定入口，检查本机版本和 IPC。遇到同版本内容冲突时先停止，保留已发布内容供核对。

## GitHub 发布身份与可见性

每次在当前提交正式发布时都会核验五个程序、两个元数据文件、六份 GitHub Packages 归档和双架构镜像索引的来源与物料。**签名不代表已经上架**。只有显式勾选 `github_packages` 或 `ghcr` 才会向相应注册表写入。可以先运行 `preview`，在同一主线提交上再选 `publish` 或用原标签 `resume`。同一版本只补缺，不更新已有的不同内容。

| 任务 | 除读取代码外的权限 | 身份与约束 |
| --- | --- | --- |
| PR、构建、原生测试、公共源预演和安装 | 无 | 没有写入权限 |
| GitHub 来源证明和物料清单 | `id-token: write`、`attestations: write` | `release` 环境，只向 GitHub 证明服务签发 |
| Git 标签与 Release | `contents: write` | 正式发布或恢复已有资产 |
| 公共 npm 写入 | `id-token: write` | `release` 环境，单个包名的六个版本使用 OIDC |
| GitHub Packages、GHCR 各自的预检与消费 | `packages: read` | 当前任务的只读 `GITHUB_TOKEN` |
| GitHub Packages、GHCR 各自的写入 | `packages: write` | `release` 环境，各任务使用独立的 `GITHUB_TOKEN` |

- 保持普通 Actions 的默认权限只读。组织策略需允许工作流声明上述权限，允许使用固定提交的 Actions。源仓库必须公开，以便 npm 生成公开来源证明。GitHub 的包发布不需要手工添加 PAT、npm 令牌或签名私钥。
- [GitHub Packages 的 npm 源](https://docs.github.com/en/packages/working-with-a-github-packages-registry/working-with-the-npm-registry)使用 `npm.pkg.github.com`，包名同为 `@wcpe/mcbot`。两个注册表的版本号相同，压缩包内的源配置不同，摘要分别计算。工作流按版本、源、提交和摘要检查。GitHub 源依靠已签名的归档和安装锁文件核对，不假定该源提供 npmjs 的 provenance。
- [GHCR](https://docs.github.com/en/packages/working-with-a-github-packages-registry/working-with-the-container-registry) 使用 `ghcr.io/wcpe/mcbot:X.Y.Z`。ORAS 从已测试归档按摘要复制多架构索引，未写入 `latest`。同名标签已经指向其他摘要时会停止。消费端用 `@sha256:…` 拉取，分别在两种 Linux 原生运行器上执行[容器验收](../../container/README.md)。
- 新包默认私有，公开仓库的可见性不会自动替你公开这些包。首次发布后按需求在每个包的设置里选择可见性。若以前手工创建过同名包，先确认已关联 `wcpe/mcbot`，在 Manage Actions access 中给该仓库写入权限。其他消费仓库仅需要读取权限。即使包公开，GitHub npm 源也需要认证，公开容器允许匿名拉取。详见[包访问控制](https://docs.github.com/en/packages/learn-github-packages/configuring-a-packages-access-control-and-visibility)。
- GitHub 的证明涵盖本次构建产物，包含待选渠道的归档和索引摘要。没有将签名另推到容器注册表，验证时不要指定 `--bundle-from-oci`。历史版本缺少证明时应报告不可验证，不能用新提交代签。历史 GitHub Packages 归档恢复依赖包内容、版本标签和清单校验，不等于补发旧版本的来源证明。

GHCR 验收使用运行器提供的本地 Docker 套接字。拉取时通过临时配置隔离登录信息，按摘要检查和运行容器时仍连接同一守护进程。本地直接调用 `container/registry.sh verify` 时，需将 `DOCKER_HOST` 指向测试实例的 Unix 套接字。仅设置 Docker 上下文会在切换配置目录时丢失连接选择。

## 核验 GitHub 来源和物料

使用最新版 [GitHub CLI](https://cli.github.com/manual/gh_attestation_verify) 与 jq。先从受信任的受保护主线或发布审批记录取得期望的完整提交号，避免从待检查文件反推期望值。使用有仓库及证明读取权限的登录身份。下例在下载目录中执行，可将 `file` 替换为同版其他程序、`manifest.json`、`checksums.txt`、从 GitHub Packages 取出的原始 `.tgz` 或 `oci://ghcr.io/wcpe/mcbot@sha256:…`。私有容器需要先用只读身份登录。

```bash
set -euo pipefail
file=mcbot-linux-amd64
: "${REVISION:?需要受信任的发布提交}"
policy=(--repo wcpe/mcbot --source-ref refs/heads/main --source-digest "$REVISION"
  --signer-workflow wcpe/mcbot/.github/workflows/release.yml --deny-self-hosted-runners)
gh attestation verify "$file" "${policy[@]}" --predicate-type https://slsa.dev/provenance/v1
gh attestation verify "$file" "${policy[@]}" --predicate-type https://cyclonedx.org/bom --format json |
  jq -e '.[0].verificationResult.statement.predicate' > sbom.json
jq -e '.components[] | select(.name == "github.com/wcpe/mcproto") | .version' sbom.json
```

工作流使用 [GitHub Artifact Attestations](https://docs.github.com/en/actions/how-tos/secure-your-work/use-artifact-attestations/use-artifact-attestations) 同时签发 SLSA 来源证明和 CycloneDX 1.6 清单。物料清单按各个目标实际链接的 Go 模块生成，包含每个目标、GitHub npm 归档及镜像索引的 SHA-256。镜像索引关联 Linux 的两个程序，平台版本关联对应的原生文件，入口关联五个可选依赖。各版本使用独立的文件摘要和含完整版本的 npm PURL。验证程序时，还应使用[离线校验](distribution.md#校验下载结果)检查嵌入的 Go 模块版本和程序字节。不要把带有 `verified` 字样的来历不明 JSON 作为验签依据。

工作流在发布标签前查询并核验已有证明，缺项才签发。校验器会重新读取 GitHub 的签名与证书，核对 GitHub 托管运行器、仓库、工作流、主线、提交、全部对象摘要和 SBOM。任一证明缺失、签名无效或内容不符均阻断发布。若只想恢复主线已经推进的旧版 GitHub Release，使用 `resume` 且不勾选其他渠道，此时不会签发历史证明。

## 本地检查

使用 Node.js 24、npm 11 和 [yq v4](https://github.com/mikefarah/yq) 执行 `npm --prefix npm run test:publish`。另外用 `node --test internal/release/inventory.test.mjs` 检查证明策略。普通 CI 只预演状态迁移、权限约束和失败恢复，不执行注册表写入。包的离线构建和安装演练见[分发指南](distribution.md)。
