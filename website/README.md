# mcbot 文档站

[mcbot 文档](https://mcbot.wcpe.top/) 和 [mcproto 文档](https://mcproto.wcpe.top/) 分别构建和部署。本站使用 Docusaurus 3，直接读取仓库中的 Markdown，中文和英文搜索索引随静态文件发布。

## 本地预览

使用 Node.js 24 和 [package.json](package.json) 指定的 pnpm 10.32.1。在仓库根目录执行以下命令。

```sh
cd website
corepack pnpm install --frozen-lockfile
corepack pnpm build
corepack pnpm serve --host 127.0.0.1 --no-open
```

打开终端显示的本地地址。写作时可用 `corepack pnpm start` 热更新。验收搜索时请先构建，再预览生产站点。已按指定版本安装 pnpm 的环境可以直接运行 `pnpm`。

## 维护文档

1. 修改原始 Markdown 文件。同站链接使用相对路径和标题锚点。链接到仓库源码的相对路径会转换成 GitHub 链接。
2. 在 [site.json](site.json) 的 `nav` 中登记要公开的页面。每项依次填写仓库相对路径、稳定的页面名、导航标题。首页使用 `index`，其他页面名不含扩展名。已有页面改名时保留原页面名，旧书签才能继续使用。
3. 新增文档目录时同步更新 [Docs Sync](../.github/workflows/docs-sync.yml) 的 PR 和推送触发路径。只登记适合公开的内容。
4. 运行 `corepack pnpm build`。Docusaurus 检查页面和正文链接，[产物检查](scripts/check-site.mjs) 核对自定义域名、站点互链、旧页面文件、搜索索引和锚点。只提交源文件和锁文件。

## 发布

PR 只构建和检查。推送到 `main` 或在 Actions 中选择 `main` 手动运行 Docs Sync 时，工作流将 `website/build` 上传到 GitHub Pages。Pages 发布源使用 GitHub Actions，自定义域名和强制 HTTPS 由仓库的 Pages 设置管理。文档部署独立于 Go 项目的版本发布。
