---
slug: /installation
sidebar_label: 安装与回退
sidebar_position: 1
---

# 安装、升级与回退

| 使用场景 | 入口 | 版本选择 |
| --- | --- | --- |
| 运行 CLI、IPC 或 Worker，含离线机器 | [Windows](#windows) 或 [Linux 与 macOS](#linux-与-macos) 的预编译程序 | 固定 GitHub Release 的 `vX.Y.Z` 和校验文件摘要，无需 Go、Node.js |
| 用本机 Go 工具链安装 CLI | [go install](#用-go-安装-cli) | `cmd/mcbot@vX.Y.Z`，与下载版分目录存放 |
| 在 Go 代码中使用机器人 | [Go SDK](#go-sdk) | 在应用模块中固定 `github.com/wcpe/mcbot/bot@vX.Y.Z` |
| Node.js 项目、全局命令或 npx | [公共 npm](../releases/distribution.md#npm-cli) | `@wcpe/mcbot@X.Y.Z`，先核对公共源已发布版本 |
| 需要按仓库管理读取权限 | [GitHub Packages](../releases/distribution.md#github-packages) | 同名同版本，先确认可见性和读取权限，再配置项目级源 |
| Linux 容器或流水线 | [多架构 OCI 归档](../../container/README.md) | 按已核验的索引摘要运行，使用 GHCR 前确认已发布 |

## 准备下载版

从空目录开始。以下两版均使用 mcproto v0.13.0，支持 `version --json`。示例默认安装 [v0.25.0](https://github.com/wcpe/mcbot/releases/tag/v0.25.0)，回退选 [v0.24.0](https://github.com/wcpe/mcbot/releases/tag/v0.24.0)。每个版本单独存放，配置、凭据和指标文件另存。

| 系统 | 机器架构 | 下载文件 |
| --- | --- | --- |
| Windows | x64 | `mcbot-windows-amd64.exe` |
| Linux | x86_64 / aarch64 | `mcbot-linux-amd64` / `mcbot-linux-arm64` |
| macOS | Intel / Apple Silicon | `mcbot-darwin-amd64` / `mcbot-darwin-arm64` |

**离线安装**只需要把目标文件、`manifest.json` 和 `checksums.txt` 原样放到 `cache/<版本>/<系统>-<架构>/`，例如 `cache/v0.25.0/linux-arm64/`。可在联网机器按表手动下载。离线机器先准备好下文的系统工具，执行对应的“选择版本”和“校验并安装”，跳过“联网下载”。不需要仓库、校验器、模块缓存或网络。

先核对校验文件本身，再用它核对清单和所选程序。下列摘要来自 GitHub 发行资产元数据（[v0.25.0](https://api.github.com/repos/wcpe/mcbot/releases/tags/v0.25.0)、[v0.24.0](https://api.github.com/repos/wcpe/mcbot/releases/tags/v0.24.0)）。换其他版本时，从可信发布记录取对应 `checksums.txt` 的 SHA-256，去掉 `sha256:` 前缀。不要从待验目录自行生成预期值。任一步失败就停止，保留原版本，在新目录重新取齐三个文件。

## Windows

使用 x64 Windows 和 PowerShell 7。请在同一会话中选择版本、校验和切换路径。

**选择版本**

```powershell
$ErrorActionPreference = 'Stop'
$v = 'v0.25.0'
$pin = switch ($v) {
    'v0.25.0' { 'bc00b49d4fa361594562cb59ebc013c2c331ef783ada177b18dbfebe23bb1246' }
    'v0.24.0' { '16e13af12155360a32f86fc8e7be6cc5e52b9fb6c7a757f6e48530cda77fc4bb' }
    default { throw '请先核对该版本的发行记录' }
}
if ([Runtime.InteropServices.RuntimeInformation]::OSArchitecture -ne 'X64') { throw '需要 Windows x64' }
$file = 'mcbot-windows-amd64.exe'
$cache = Join-Path $PWD "cache/$v/windows-amd64"
$bin = Join-Path $env:LOCALAPPDATA "mcbot/release/$v"
```

**联网下载**（已有缓存则跳过）

```powershell
New-Item -ItemType Directory -Path $cache | Out-Null
foreach ($name in 'manifest.json', 'checksums.txt', $file) {
    Invoke-WebRequest "https://github.com/wcpe/mcbot/releases/download/$v/$name" -OutFile (Join-Path $cache $name)
}
```

**校验并安装**

```powershell
$sums = Join-Path $cache 'checksums.txt'
if ((Get-FileHash -LiteralPath $sums -Algorithm SHA256).Hash -ne $pin) { throw '校验文件不符' }
$lines = Get-Content -LiteralPath $sums
$manifest = Join-Path $cache 'manifest.json'
$src = Join-Path $cache $file
$metaHash = (Get-FileHash -LiteralPath $manifest -Algorithm SHA256).Hash.ToLowerInvariant()
$hash = (Get-FileHash -LiteralPath $src -Algorithm SHA256).Hash.ToLowerInvariant()
if ($lines -cnotcontains "$metaHash  manifest.json" -or $lines -cnotcontains "$hash  $file") { throw '清单或程序摘要不符' }
$m = Get-Content -Raw -LiteralPath $manifest | ConvertFrom-Json
$a = @($m.assets | Where-Object { $_.file -ceq $file })
if ($m.schemaVersion -ne 1 -or $m.version -cne $v -or $a.Count -ne 1 -or
    $a[0].goos -cne 'windows' -or $a[0].goarch -cne 'amd64' -or
    $a[0].sha256 -cne $hash -or $a[0].size -ne (Get-Item -LiteralPath $src).Length) { throw '清单不符' }

$exe = Join-Path $bin 'mcbot.exe'
New-Item -ItemType Directory -Path $bin -Force | Out-Null
if (!(Test-Path -LiteralPath $exe)) { [IO.File]::Copy($src, $exe) }
if ((Get-FileHash -LiteralPath $exe -Algorithm SHA256).Hash -ne $hash) { throw '安装目录已有不同程序' }
$info = & $exe version --json | ConvertFrom-Json
if ($LASTEXITCODE -ne 0 -or $info.build -cne 'release' -or $info.version -cne $v -or
    $info.moduleVersion -cne $v -or $info.revision -cne $m.revision -or
    $info.mcprotoVersion -cne $m.mcprotoVersion -or $info.goos -cne 'windows' -or
    $info.goarch -cne 'amd64') { throw '运行版本不符' }
$info
```

## Linux 与 macOS

需要 Bash、jq、awk、install、cmp，Linux 用 `sha256sum`，macOS 用 `shasum`。联网下载还需要 curl。Apple Silicon 请在原生终端中运行。

**选择版本**

```bash
v=v0.25.0
case "$v" in
  v0.25.0) pin=bc00b49d4fa361594562cb59ebc013c2c331ef783ada177b18dbfebe23bb1246 ;;
  v0.24.0) pin=16e13af12155360a32f86fc8e7be6cc5e52b9fb6c7a757f6e48530cda77fc4bb ;;
  *) echo '请先核对该版本的发行记录' >&2; exit 1 ;;
esac
case "$(uname -s)/$(uname -m)" in
  Linux/x86_64) os=linux; arch=amd64 ;;
  Linux/aarch64|Linux/arm64) os=linux; arch=arm64 ;;
  Darwin/x86_64) os=darwin; arch=amd64 ;;
  Darwin/arm64) os=darwin; arch=arm64 ;;
  *) echo '没有对应的发行文件' >&2; exit 1 ;;
esac
if [[ $os == linux ]]; then sha=(sha256sum); else sha=(shasum -a 256); fi
file="mcbot-$os-$arch"
cache="$PWD/cache/$v/$os-$arch"
bin="$HOME/.local/opt/mcbot/release/$v"
```

**联网下载**（已有缓存则跳过）

```bash
(
  set -eu
  mkdir -p "$(dirname "$cache")"
  mkdir "$cache"
  for name in manifest.json checksums.txt "$file"; do
    curl -fL "https://github.com/wcpe/mcbot/releases/download/$v/$name" -o "$cache/$name"
  done
)
```

**校验并安装**

```bash
(
  set -euo pipefail
  cd "$cache"
  printf '%s  checksums.txt\n' "$pin" | "${sha[@]}" -c -
  awk -v f="$file" '$2==f || $2=="manifest.json" {print; n++} END {exit n!=2}' checksums.txt |
    "${sha[@]}" -c -
  hash=$(awk -v f="$file" '$2==f {print $1}' checksums.txt)
  jq -e --arg v "$v" --arg f "$file" --arg os "$os" --arg arch "$arch" \
    --arg hash "$hash" --argjson size "$(wc -c < "$file")" '
    .schemaVersion == 1 and .version == $v and
    ([.assets[] | select(.file == $f)] | length == 1 and
     (.[0] | .goos == $os and .goarch == $arch and .sha256 == $hash and .size == $size))
  ' manifest.json >/dev/null || { echo '清单不符' >&2; exit 1; }

  mkdir -p "$bin"
  if [[ ! -e $bin/mcbot && ! -L $bin/mcbot ]]; then install -m 0755 "$file" "$bin/mcbot"; fi
  cmp "$file" "$bin/mcbot"
  "$bin/mcbot" version --json | jq -e --slurpfile m manifest.json --arg os "$os" --arg arch "$arch" '
    select(.build == "release" and .version == $m[0].version and .moduleVersion == .version and
           .revision == $m[0].revision and .mcprotoVersion == $m[0].mcprotoVersion and
           .goos == $os and .goarch == $arch)' || { echo '运行版本不符' >&2; exit 1; }
)
```

`install -m 0755` 给安装副本设置执行权限，不改离线缓存。已有文件不同时 `cmp` 会报错。已有副本内容相同但缺执行权限时，在确认摘要后用 `chmod +x "$bin/mcbot"` 恢复权限并重新校验。

## 用 Go 安装 CLI

需 Go 1.26.2 或更高版本和可用的模块源，Bash 示例还需 jq。带版本后缀的 [`go install`](https://go.dev/ref/mod#go-install) 将程序安装到指定的 `GOBIN`，不修改当前项目的依赖。使用本机目标平台，清除交叉编译设置。首次编译可能需要联网，隔离环境优先使用下载版。

**Windows PowerShell**

```powershell
$ErrorActionPreference = 'Stop'
$v = 'v0.25.0'
$bin = Join-Path $env:LOCALAPPDATA "mcbot/go/$v"
$exe = Join-Path $bin 'mcbot.exe'
if (!(Test-Path -LiteralPath $exe)) {
    $savedBin, $savedWork = $env:GOBIN, $env:GOWORK
    try {
        $env:GOBIN = $bin
        $env:GOWORK = 'off'
        go install "github.com/wcpe/mcbot/cmd/mcbot@$v"
        if ($LASTEXITCODE -ne 0) { throw '安装失败' }
    } finally {
        $env:GOBIN, $env:GOWORK = $savedBin, $savedWork
    }
}
$info = & $exe version --json | ConvertFrom-Json
if ($LASTEXITCODE -ne 0 -or $info.build -cne 'module' -or
    $info.version -cne $v -or $info.moduleVersion -cne $v) { throw '模块版本不符' }
$info
```

**Linux 与 macOS**

```bash
v=v0.25.0
bin="$HOME/.local/opt/mcbot/go/$v"
(
  set -euo pipefail
  if [[ ! -e $bin/mcbot && ! -L $bin/mcbot ]]; then
    GOWORK=off GOBIN="$bin" go install "github.com/wcpe/mcbot/cmd/mcbot@$v"
  fi
  "$bin/mcbot" version --json | jq -e --arg v "$v" \
    'select(.build == "module" and .version == $v and .moduleVersion == $v)'
)
```

本地构建的 `build` 为 `module`，`revision` 可能为 `unknown`。用 `go version -m` 加可执行文件路径核对主模块和实际依赖，不要用 Release 二进制的摘要校验本地构建。

## 切换版本与排查 PATH

仅在安装校验通过后继续。首次切换会保存当前 PATH，后续切换会用新目录替换上次选择，不叠加旧版本。以下命令仅影响当前终端。需要持久生效时，把选定版本的目录放到用户 PATH 前面。服务或 CI 优先直接使用已核验的绝对路径。

**Windows PowerShell**

```powershell
if (!(Test-Path Variable:mcbotOriginalPath)) { $mcbotOriginalPath = $env:Path }
if (!(Test-Path -LiteralPath (Join-Path $bin 'mcbot.exe') -PathType Leaf)) { throw '未找到安装文件' }
$env:Path = "$bin;$mcbotOriginalPath"
Get-Command mcbot -All | Select-Object CommandType, Name, Path
where.exe mcbot
$resolved = Get-Command mcbot
if ($resolved.CommandType -eq 'Application' -and $resolved.Path -eq (Join-Path $bin 'mcbot.exe')) {
    & $resolved.Path version --json
} else {
    throw '检查别名、函数或旧版路径'
}
```

**Linux 与 macOS**

```bash
mcbot_original_path=${mcbot_original_path:-$PATH}
export PATH="${bin:?请先校验安装文件}:$mcbot_original_path"
hash -r
type -t mcbot
type -a -p mcbot
if [[ $(type -t mcbot) == file && $(type -p mcbot) == "$bin/mcbot" ]]; then
  "$bin/mcbot" version --json
else
  echo '检查别名、函数或旧版路径' >&2
  false
fi
```

1. **定位旧版本**。检查首个命中项及 `version`、`build`、`mcprotoVersion`。若命中别名、函数、npm 启动器或旧的 Go 目录，先用绝对路径确认目标文件，再调整相应配置并重新打开终端。PowerShell 可执行 `& $exe version --json`，Bash 用 `"$bin/mcbot" version --json`。
2. **升级**。例如正在使用 v0.24.0，先保留旧版和原配置，设置 `v` 为 `v0.25.0`，重做同一渠道的选择、安装和校验。停止旧进程再切换 PATH 或服务启动路径，重启并核对命中路径和版本。
3. **回退**。选择 `v0.24.0`，重新核验原缓存和安装副本，或复用旧版 `GOBIN`。重新切换路径并启动，确认显示 `v0.24.0`。更换程序不会改变已运行的进程。旧版仅支持原有逐行 JSON 命令，回退时暂停 IPC v1 的协商、取消和终态等待，按[版本差异](../ipc/README.md#版本与兼容)检查退出。Worker 和真实连接另见[切换检查](../development/dependency-upgrades.md#固定版本切换与回退)。

## 卸载 CLI

停止相关进程。确认 `bin` 指向准备卸载的版本目录。下列命令恢复本次会话的原 PATH，只移除选中的可执行文件。如手动修改过持久 PATH 或服务启动路径，单独移除对应条目。保留其他版本、离线缓存和用户配置。

**Windows PowerShell**

```powershell
if (Test-Path Variable:mcbotOriginalPath) { $env:Path = $mcbotOriginalPath }
Remove-Item -LiteralPath (Join-Path $bin 'mcbot.exe')
Get-Command mcbot -All -ErrorAction SilentlyContinue | Select-Object CommandType, Name, Path
```

**Linux 与 macOS**

```bash
export PATH="${mcbot_original_path:-$PATH}"
hash -r
rm -- "${bin:?请先确认要卸载的版本目录}/mcbot"
type -t mcbot || true
type -a -p mcbot || true
```

## Go SDK

调用 `Bot.Abilities()` 时请先检查返回的 `known`。进入新世界或重新配置会清空旧的能力状态，收到完整的服务端能力包后才重新标为已知。`SetFlying` 成功表示发送请求已入队，实际飞行仍取决于服务端。

需要观察系统消息时，可以在启动收包循环之前设置 `Bot.OnSystemMessage`。回调在收包线程同步执行，只提供普通系统消息的字面文本，忽略动作栏。请避免在回调中阻塞、记录私人消息或等待另一个数据包。文件场景中的[响应匹配](../cli/responses.md)使用同一入口。

在应用模块中用 [`go get` 管理依赖](https://go.dev/doc/modules/managing-dependencies)。这一步会修改模块文件，不安装 CLI。以下示例在空目录中执行，已有项目跳过 `go mod init`。若要排除本地工作区影响，在独立终端先执行 `export GOWORK=off`，PowerShell 用 `$env:GOWORK = 'off'`。

```sh
go mod init example.org/mcbotdemo
go get github.com/wcpe/mcbot/bot@v0.25.0
```


保存为 `main.go`。示例用 mcproto 的回环测试服完成 1.21.1 离线登录与配置，检查对端实际收到的配置确认。它不需要外部游戏服或账号。

```go
package main

import (
	"context"
	"fmt"
	"net"
	"time"

	"github.com/wcpe/mcbot/bot"
	"github.com/wcpe/mcproto/testkit"
)

func main() {
	finished := make(chan struct{}, 1)
	server := &testkit.MockServer{
		Addr: "127.0.0.1:0", Configuration: true,
		OnConfigurationFrame: func(_ net.Conn, frame []byte) {
			// 协议 767 的配置完成确认只有一个字节。
			if len(frame) == 1 && frame[0] == 0x03 {
				select {
				case finished <- struct{}{}:
				default:
				}
			}
		},
	}
	if err := server.Listen(); err != nil {
		panic(err)
	}
	defer server.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	b := &bot.Bot{Protocol: 767, Username: "DemoBot", ViewDistance: 4}
	if err := b.ConnectContext(ctx, server.BoundAddr().String()); err != nil {
		panic(err)
	}
	defer b.Close()
	select {
	case <-finished:
		fmt.Println("服务端收到配置完成确认")
	case <-ctx.Done():
		panic(ctx.Err())
	}
}
```

```sh
go mod tidy
go list -m github.com/wcpe/mcbot github.com/wcpe/mcproto
go run .
```

空项目预期选中 `v0.25.0` 和 `v0.13.0`，最后打印 `服务端收到配置完成确认`。这一步只检查握手。长连接应用还需要运行 `Bot.Run` 处理入站消息，并在退出时调用 `Close`。插件业务结果由真实服务端判定。

已有项目的其他依赖可能选中更高版本。升级前保存 `go.mod` 与 `go.sum`，回退时一起恢复，重新构建并检查实际依赖。移除 SDK 时删除相关导入和调用，再运行 `go mod tidy` 并检查差异。
