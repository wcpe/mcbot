# @wcpe/mcbot

[mcbot](https://github.com/wcpe/mcbot) 的原生命令行工具。在支持的系统上只需安装 `@wcpe/mcbot`。npm 会根据当前 Node.js 的操作系统和 CPU 下载入口和对应的一个原生版本。无需 Go 工具链、安装脚本或额外的下载命令。

以下示例适用于公共 npm 源。

```sh
npm install -g @wcpe/mcbot
mcbot version --json
npx @wcpe/mcbot --help
```

固定版本时使用 `@wcpe/mcbot@X.Y.Z`，升级时使用 `npm install -g @wcpe/mcbot@latest`。带平台后缀的版本由入口通过精确别名选择。直接安装这些版本会缺少统一的 `mcbot` 入口。

项目内安装可使用 `npm install --save-exact @wcpe/mcbot`，然后运行 `npx --no mcbot version --json`。使用 `mcbot -ipc` 时标准输入和输出是逐行 JSON，发送 `{"cmd":"quit"}` 可正常退出。

使用 GitHub Packages 时，请按[分发指南](https://github.com/wcpe/mcbot/blob/main/docs/releases/distribution.md#github-packages)在独立项目中配置 `@wcpe` 的注册表和读取权限，然后在项目内安装。`npm install -g` 不读取项目级 `.npmrc`。入口和平台版本应来自同一渠道，切换源时要核对锁文件。

支持 Linux 和 macOS 的 x64、arm64 以及 Windows x64。缺少平台版本时请核对注册表、读取权限和版本，并使用 `--include=optional` 重新安装。程序会校验原生文件的 SHA-256，校验失败时停止，不会改用 PATH 中的其他版本。
