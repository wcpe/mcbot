# @wcpe/mcbot

[mcbot](https://github.com/wcpe/mcbot) 的原生命令行工具。主包按当前 Node.js 的操作系统和 CPU 选择同版本的平台包，不需要本地 Go 工具链。安装阶段没有下载脚本。

以下示例适用于公共 npm 源。

```sh
npm install -g @wcpe/mcbot
mcbot version --json
npx @wcpe/mcbot --help
```

项目内安装可使用 `npm install --save-exact @wcpe/mcbot`，然后运行 `npx --no mcbot version --json`。使用 `mcbot -ipc` 时标准输入和输出是逐行 JSON，发送 `{"cmd":"quit"}` 可正常退出。

使用 GitHub Packages 时，请按[分发指南](https://github.com/wcpe/mcbot/blob/main/docs/distribution.md#github-packages)在独立项目中配置 `@wcpe` 的注册表和读取权限，然后在项目内安装。`npm install -g` 不读取项目级 `.npmrc`。主包与平台包应来自同一渠道，切换源时要核对锁文件。

支持 Linux 和 macOS 的 x64、arm64 以及 Windows x64。缺少平台包时请核对注册表、读取权限和版本，并使用 `--include=optional` 重新安装。程序会校验原生文件的 SHA-256，校验失败时停止，不会改用 PATH 中的其他版本。
