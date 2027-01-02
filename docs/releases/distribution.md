---
slug: /distribution
sidebar_label: 发行与校验
sidebar_position: 1
---

# 发行文件与离线校验

只安装一个平台时，直接按[安装与回退指南](../installation/README.md)核对三份文件。下文面向需要构建、打包或验证整套发行资产的维护者。

带版本化清单的发行包在同一目录提供五个原生程序和两个元数据文件。v0.18.0 及更早版本仍以各自的 GitHub Release 为准，不会补写旧资产。

| Go 目标 | npm os / cpu | 固定文件名 |
| --- | --- | --- |
| linux/amd64 | linux / x64 | `mcbot-linux-amd64` |
| linux/arm64 | linux / arm64 | `mcbot-linux-arm64` |
| windows/amd64 | win32 / x64 | `mcbot-windows-amd64.exe` |
| darwin/amd64 | darwin / x64 | `mcbot-darwin-amd64` |
| darwin/arm64 | darwin / arm64 | `mcbot-darwin-arm64` |

包的目标标记依据 [npm 的 os 和 cpu 字段](https://docs.npmjs.com/cli/v11/configuring-npm/package-json/#os)。表中列出的是文件映射，不能据此推断某个注册表中已有对应的包。

## 从源码构建

在有完整 Go 工具链和 Git 的干净检出目录下执行。以下示例使用 Bash，PowerShell 可先设置 `$env:GOWORK = 'off'`。`v0.0.0` 仅用作本地演练版本。

```bash
export GOWORK=off
go build -mod=readonly -o bin/release ./internal/release
bin/release build -dir dist -version v0.0.0 -revision "$(git rev-parse HEAD)"
bin/release verify -dir dist -version v0.0.0 -revision "$(git rev-parse HEAD)"
```

`build` 在无远端的临时 Git 仓库检出目标提交，并仅在副本中建立标签来生成模块版本。每个目标编译一次，关闭 CGO 和工作区，使用 `-trimpath` 和只读模块模式。读取五份二进制的 Go 构建信息并核验全部文件，再一次性交付新目录。拒绝覆盖已有目录。分发渠道须复用这些文件。

若同一提交打标签前已经在本地构建过，强制 `GOPROXY=off` 可能复用旧的伪版本。版本不符会阻断构建。使用独立模块缓存或指向已准备好的本地文件代理，保留校验。离线核验成品无需 Go 模块缓存。

## npm CLI

公共 npm 和 GitHub Packages 均使用一个包名 `@wcpe/mcbot`。每次发行生成六份归档。用户只安装正式版入口，npm 按当前 Node.js 的系统和架构下载一个原生版本。无需 Go 工具链、安装脚本或额外下载命令。

| 用途 | `@wcpe/mcbot` 的版本 | 发布标签 |
|---|---|---|
| 入口 | `X.Y.Z` | `latest` |
| Linux x64 | `X.Y.Z-linux-x64` | `platform-linux-x64` |
| Linux arm64 | `X.Y.Z-linux-arm64` | `platform-linux-arm64` |
| Windows x64 | `X.Y.Z-win32-x64` | `platform-win32-x64` |
| macOS x64 | `X.Y.Z-darwin-x64` | `platform-darwin-x64` |
| macOS arm64 | `X.Y.Z-darwin-arm64` | `platform-darwin-arm64` |

入口的 `optionalDependencies` 使用 [npm 别名](https://docs.npmjs.com/cli/v11/using-npm/package-spec/#aliases)。例如 Windows x64 的本地依赖键 `@wcpe/mcbot-win32-x64` 指向 `npm:@wcpe/mcbot@X.Y.Z-win32-x64`。依赖键只决定安装目录。注册表查询、信任配置和来源证明都使用 `@wcpe/mcbot`。入口精确锁定平台版本，避免浮动标签引入其他发行版的文件。

使用旧布局的用户请改装新版入口。项目升级后核对锁文件中别名的 `name` 为 `@wcpe/mcbot`、`version` 含平台后缀，`resolved` 来自目标源。启动器会核对版本、架构、提交、源与程序摘要，并拒绝旧的独立平台包。

### 维护者本地验证

在仓库根目录准备已校验的完整 `dist`，使用 Go、Node.js 24、npm 11 和 tar。工具没有第三方 Node.js 依赖。下面的命令在 POSIX shell 中生成本地压缩包，测试时在回环地址启动只读临时注册表，不发布到任何外部渠道。三条命令共用同一次测试的工作目录，结束后回收安装环境及压缩包。

```sh
go run -p=2 ./internal/testrun -- sh -ec '
  npm --prefix npm run pack:cli -- --dir dist --registry npm --out "$MC_TEST_WORK/packages/npm"
  npm --prefix npm run pack:cli -- --dir dist --registry github --out "$MC_TEST_WORK/packages/github"
  npm --prefix npm test -- --dir dist --packs "$MC_TEST_WORK/packages/npm" --github "$MC_TEST_WORK/packages/github"
'
```

打包调用 `internal/release verify`，可附加 `--version vX.Y.Z --revision <完整提交号>` 绑定目标。不覆盖已有输出目录。检查全部五个平台的文件、摘要和依赖后才调用 `npm pack --offline --ignore-scripts`。入口文件为 `wcpe-mcbot-X.Y.Z.tgz`，平台文件为 `wcpe-mcbot-X.Y.Z-<os>-<cpu>.tgz`，原生程序返回 `vX.Y.Z`。

`--registry` 只接受 `npm`（默认）或 `github`。前者在包内声明公共 npm 源和公开访问级别，后者声明 `https://npm.pkg.github.com/`，包关联 `wcpe/mcbot`。两套包的注册表元数据不同，应分别计算包摘要。内部原生文件必须与同一份清单逐字节一致。只验公共源时可省略第二条命令和测试参数 `--github`。

### 安装与运行

以下命令要求目标注册表已提供正式入口和对应平台版本。公共源发布需先完成[单包绑定和预演](trusted-publishing.md)，`X.Y.Z` 应替换为所选注册表实际可用的版本。

```sh
npm install -g @wcpe/mcbot@X.Y.Z
mcbot version --json

npm install --save-exact @wcpe/mcbot@X.Y.Z
npx --no mcbot -ipc

npx --yes @wcpe/mcbot@X.Y.Z version --json
```

入口透传参数和标准流，支持带空格的参数。`-ipc` 的标准输入使用逐行 JSON，可发送 `{"cmd":"ping"}` 和 `{"cmd":"quit"}`。POSIX 支持直接替换进程时保留 PID，其余环境通过子进程转发信号和退出状态。Windows 需要有序收尾时请发送 `quit`，强制终止进程不等同于控制台 Ctrl+C。

如果安装时省略了可选依赖，请使用 `--include=optional` 重新安装并核对包源、读取权限及 Node.js 架构。缺少本机程序、版本或提交不符、长度或 SHA-256 错误都会阻断启动，不会从网络补下载或改用 PATH 中的程序。

### GitHub Packages

手动工作流支持独立启用[GitHub Packages 发布](trusted-publishing.md#github-发布身份与可见性)。运行真实源命令前，先确认入口和五个平台版本均可从该源读取。

在独立消费项目中，将[配置模板](../../npm/github.npmrc)的两行合并到项目根目录的 `.npmrc`。保留环境变量占位符，不要将真实凭据写进文件。此映射影响项目内所有 `@wcpe` 包，其余作用域继续使用原来的源。请在项目内安装，`npm install -g` 不读取[项目级配置](https://docs.npmjs.com/cli/v11/configuring-npm/npmrc/#per-project-config-file)，可能从其他源安装同名包。无需修改用户全局设置。

```ini
@wcpe:registry=https://npm.pkg.github.com/
//npm.pkg.github.com/:_authToken=${GITHUB_PACKAGES_TOKEN}
```

本机通过环境变量 `GITHUB_PACKAGES_TOKEN` 提供具有 `read:packages` 和目标包读取权限的 GitHub PAT（classic）。即使是公开 npm 包，GitHub 源也要求认证。Actions 消费任务可将有权读取该包的 `GITHUB_TOKEN` 映射到此变量，授予 `packages: read`。其他仓库需先获得对这些包的 Actions 访问权限。详见 [GitHub npm 注册表](https://docs.github.com/en/packages/working-with-a-github-packages-registry/working-with-the-npm-registry)。

```sh
npm config get @wcpe:registry
npm install --save-exact --include=optional @wcpe/mcbot@X.Y.Z
npm exec --offline --no -- mcbot version --json
```

核对第一条命令输出为 `https://npm.pkg.github.com/`，再安装。切换源时使用独立项目和缓存，检查锁文件中入口与平台版本的 `resolved`，避免复用另一注册表的地址。若遇到 401/403，先核对读权限和包可见性。npm 可能跳过不可用的可选依赖，必须运行最后一条版本查询，并核对修订和平台。启动器拒绝目标注册表不同的依赖，实际来源还需用锁文件或请求记录确认。

GitHub Packages 发布任务应使用关联仓库的工作流身份，单独授予 `packages: write`。当前只读 CI 没有该权限，也不会尝试发布。公共 npm 源的 OIDC 绑定只适用于公共源。

## 真实渠道消费验证

发布后使用维护工具的 `consume` 命令从真实渠道安装固定版本。它在独立工作目录中运行，Go 消费与回退安装会在各自的临时配置目录内关闭工具链遥测，避免后台写入与清理冲突。该设置仅作用于消费子进程。工具不读取本地 Go 工作区、npm 用户配置或 Docker 默认凭据，也不会发布、覆盖或删除任何渠道内容。默认验证 GitHub Release、Go 模块和公共 npm。每个渠道单独记录 `passed` 或 `failed`，一个渠道失败时仍继续验证其他渠道，并以非零退出码结束。

```bash
GOWORK=off go run -p=2 ./internal/testrun -- go run -mod=readonly ./internal/release consume \
  -version v0.25.0 \
  -revision 51f179668f71de3a5d2085a4447762af8a0f8c26 \
  -channels release,go,npm
```

通过[测试入口](../development/test-artifacts.md)执行时，消费工具默认把 `consumer.json` 写入本轮报告目录，安装副本和冷缓存随命令退出清理。仅需复查结果时不要指定 `-work-dir`。显式指定该参数会保留整份工作目录，显式 `-report` 覆盖默认报告位置，位于托管目录之外的输出需自行收尾。

`-revision` 填目标版本的完整提交号，可从对应 Release 的 `manifest.json` 核对。只有当前检出与标签指向同一提交时才可使用 `git rev-parse HEAD`。示例不传 `-previous`，因此**不覆盖旧版回退**。当前工具会对旧版也要求 `exiting`，而 v0.24.0 没有该事件。验证这一组合时请按[回退流程](../installation/README.md#切换版本与排查-path)单独启动旧版，检查 `ready`、`pong` 和退出码 0，并分别记录两项结果。

验证内容包括公开 Release 的七项资产、清单依赖和 SHA-256、本机程序版本与 IPC，Go 模块的冷缓存 `go install` 和可选的旧版本回退，以及 npm 的项目安装、离线锁文件重装、npx、全局安装、平台归档摘要和 IPC。`-previous` 是可选的旧版本回退检查。报告只保存渠道、来源、版本、检查项和错误摘要，不保存消费目录或凭据。短暂的网络错误、传播中的缺失资产和可恢复的注册表状态最多重查一次，权限错误、配置缺失和校验不符会直接归为永久失败。

GitHub Packages 需要在命令启动前设置具有读取权限的 `GITHUB_PACKAGES_TOKEN`，GHCR 需要显式传入已核对的多架构索引摘要。例如 `-channels github,ghcr -ghcr-digest <64位摘要>`。缺少令牌、摘要或未发布的渠道会单独失败，不会被报告为成功。`all` 会依次验证五个渠道，适合所有渠道已经实际发布的版本。

## PR 检查与原生运行

[CI](../../.github/workflows/ci.yml) 使用 `go.mod` 指定的 Go 版本和 `GOWORK=off`。PR 使用临时版本 `v0.0.0`，只读检出源码，禁用凭据持久化。检查不需要生产凭据、包写入权限或受控服务器。

1. 在 Linux amd64 检查受控 Go 文件的 `gofmt`、`go vet`、[独立构建与全量测试](../../README.md#独立构建检查)，再执行 `go test -mod=readonly -race -count=1 ./...`。本地复现格式检查时使用 LF 检出。
2. 由 Linux amd64 生成五个平台的候选文件，核对清单、目标架构、嵌入的 Go 构建信息与 `sha256sum`。在副本中损坏一个程序并确认校验失败。macOS x64 和 arm64 保留交叉编译文件，CI 不申请 macOS 运行器。
3. Windows amd64、Linux amd64 和 Linux arm64 三个[托管运行器](https://docs.github.com/en/actions/reference/runners/github-hosted-runners)按本次运行的产物 ID 下载同一批文件，分别校验本机程序，运行 `version --json`，向 `-ipc` 发送 `ping`、`quit`，核对 `ready`、`pong` 和正常退出。平台不匹配或超时均失败。Linux amd64 在第一步执行[竞态检测](https://go.dev/doc/articles/race_detector)，另两个平台分别在本机执行同一条竞态检测命令。
4. Linux 打包任务复用同一份发行目录，另存 npm 压缩包。三个运行器按本次产物 ID 下载这些包，在本地只读注册表验证全局安装、项目内安装、锁文件重装、npx、进程退出和缺失依赖，同时检查验签安装能保留全部六个版本。两个源还用 npm 的 `--os=darwin` 和 `--cpu` 指定架构，核对实际下载的入口与平台归档、锁文件、文件大小和 SHA-256。Linux 上同时检查执行位。这些静态检查不覆盖 macOS 上的启动、IPC 或竞态行为。测试不需要 npm 账号或发布权限。
5. 从同一份发行目录生成[多架构 OCI 归档](../../container/README.md)，由两台 Linux 运行器按产物 ID 获取。各自按同一个索引摘要启动本机架构，核对文件、进程退出和标准流。验证使用本地镜像，发布后拉取需另行记录。

仅在可信的候选文件上使用 `smoke`。例如在 Linux amd64 上执行以下命令。

```bash
bin/release smoke -dir dist -target linux/amd64 -version v0.0.0 -revision "$(git rev-parse HEAD)"
```

上述检查不连接真实游戏服务器。涉及游戏行为的验收另行在受控 Paper / Folia 环境执行，以服务端 harness 的结果文件为准。

## 校验下载结果

预先从可信源码构建上述工具，复制到离线机器。将下载的 `manifest.json`、`checksums.txt` 和目标平台程序保留原名放在同一目录。校验时不会运行待检查的程序，也不会访问网络。

```bash
bin/release verify -dir downloads -target linux/arm64
```

可以增加 `-version` 和 `-revision`，与独立获取的版本及完整提交号比较。省略 `-target` 时校验整套目录，缺失文件、多余文件、符号链接、错误平台、错误依赖或摘要不一致均导致非零退出。单平台模式仍校验整份清单与校验文件，只检查所选目标的实际二进制。

完整下载后也可以在目录内运行 `sha256sum -c checksums.txt`。摘要用于发现文件损坏，来源须另外核对。由同一不可信来源提供的文件及其摘要不能独立证明来源。正式程序的签名和物料清单可用[GitHub CLI 验证](trusted-publishing.md#核验-github-来源和物料)。

## 清单约定

- `manifest.json` 使用 UTF-8、两空格缩进、LF 行尾与固定字段顺序。`schemaVersion` 为整数 1，`version` 带 v 前缀，`revision` 是完整 Git 提交号，`goVersion` 与 `mcprotoVersion` 取自实际构建信息。
- `assets` 的顺序与上表一致。每项记录 `goos`、`goarch`、`npmOS`、`npmCPU`、`file`、字节数 `size`、小写十六进制 `sha256` 和该程序实际链接的 `dependencies`。模块按 `path` 排序，每项记录 `path` 与 `version`。
- `checksums.txt` 依次包含五个程序和 `manifest.json` 的 SHA-256，每行以两个空格分隔摘要与文件名。校验器拒绝非规范编码、重复键、未知字段及多余的校验行。
- 核对目标平台与构建信息属于静态检查。只有在目标环境启动程序并执行版本查询与 IPC 冒烟后，才记录相应平台的运行结果。

## 手动发布与恢复

从 `main` 手动运行 [release](../../.github/workflows/release.yml)。同一时间只运行一条发布工作流，不取消正在执行的发布。规划时固定触发提交和目标提交。若写入前远端 `main` 已推进，请从新主线重新运行。

| 模式 | version 输入 | 行为 |
| --- | --- | --- |
| `preview`（默认） | 留空，或指定已有标签 | 推导或定位目标版本，执行全部检查，只读核对可见的远端资产。只读身份可能看不到草稿 |
| `publish` | 留空 | 按[版本规则](../development/dependency-upgrades.md#发布决策)决定是否发布。已有同提交标签时按该版本补齐，已完整时零写入 |
| `resume` | 原标签 `vX.Y.Z` | 解析已存在的主线标签，重新校验该提交并补齐缺项。历史版本恢复时保留最新版本指向 |

用完整历史、完整标签的本地检出预览版本选择，无须工作流身份。

```bash
GOWORK=off go run -mod=readonly ./internal/release plan -mode preview
```

1. 只扫描主线正式版本及其后的提交。无交付项时记录跳过原因。只有 `build(deps)` 时递增补丁号，只有 `chore(deps)` 时跳过。首次发布从 `v0.1.0` 起，破坏性改动从 `v1.0.0` 起。已有同提交的多个稳定标签时需明确指定恢复对象。
2. 共用只读 CI 的五平台构建与校验、Windows 和 Linux 的运行验收。版本只推导一次。校验完成后按本次工作流的产物 ID 取回文件，使用触发提交上的维护工具复核完整目录、目标提交和版本。上游任务失败时没有写入任务。
3. 只给 GitHub Release 发布和恢复任务 `contents: write`。核对远端主线与轻量标签，逐项确认已有 Release、草稿及资产。新版本先创建 Go 模块标签，再创建带目标提交和清单 SHA-256 的草稿。此时 Go 标签已可见，中断时保留原标签。
4. 先上传清单与校验文件，再上传程序。每次上传都核对返回的长度与摘要。重新读取全部七个文件，确认无误后才公开草稿，最后再次读取公开结果。工作流摘要列出目标提交、版本映射、待补文件、上传进度与各阶段状态。
5. 失败后先查工作流摘要。尚无标签时使用 `publish`。已有标签时使用 `resume`，包括只创建标签、草稿部分上传、文件已齐但尚未公开、公开后缺少个别资产等情形。对同名文件只允许摘要与长度完全一致。重建内容变化、来源不明、标签移动、缺少服务端摘要、未完成的上传和不可变版本缺失文件都会停止。保留现状调查，不自动删除、移动或覆盖。

Go 模块和 GitHub Release 使用 `vX.Y.Z`。npm、GitHub Packages 和 GHCR 约定使用 `X.Y.Z`。三个渠道分别勾选，配置、最小权限和签名验证见[可信发布指南](trusted-publishing.md)。普通 CI 保持只读。恢复历史版本时，使用触发提交的渠道工具校验旧版原生文件，保留原版本号与修订。当前提交先核验来源证明和物料，再写入发布资产。历史版本可以单独恢复 GitHub Release，也可以在只勾选 GitHub Packages 时补齐同一版本的归档。旧版本不能用新提交补发 npm provenance 或 GHCR 来源证明。

恢复面向采用本清单、草稿标记和验证工具的版本。旧版已发布资产保持原样。GitHub 侧的行为见[发布记录](https://docs.github.com/en/rest/releases/releases)、[发行资产](https://docs.github.com/en/rest/releases/assets)与[标签引用](https://docs.github.com/en/rest/git/refs)。
