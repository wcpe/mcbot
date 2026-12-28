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

- 公开指南放在 [docs](../docs/) 的功能目录下，目录首页使用 `README.md`。[文档索引](../docs/README.md) 供 GitHub 读者快速查找常用入口。
- [侧边栏](sidebars.js) 根据目录自动生成。增加指南时直接添加带一级标题的 `.md` 文件。新分类可在目录里放 `_category_.json`，用 `label` 和 `position` 指定中文名称和顺序。
- 在 Markdown 顶部用 `slug` 固定已经公开的网址。移动文件时保持该值，更新所有引用它的相对链接。可用 `sidebar_label` 和 `sidebar_position` 调整标题和顺序。普通指南无需修改站点配置。
- 根目录等其他位置的公开入口在 [site.json](site.json) 的 `external` 中指定。它们与原文共用一份内容。新增此类入口时核对 [Docs Sync](../.github/workflows/docs-sync.yml) 的触发路径。
- `docs/` 内的 Markdown 默认公开。[旧版 npm 的 GitHub 入口](../docs/distribution.md)仅用于兼容历史链接，网站只收录[完整发行指南](../docs/releases/distribution.md)。以点或下划线开头的文件及目录、`AGENTS.md` 和 `CLAUDE.md` 不参与收录。临时材料放在被忽略的 `.tmp/`，敏感信息不得入库。

以下是一篇指南的文件头示例，`slug` 从站点根路径开始。

```yaml
---
slug: /example
sidebar_label: 示例指南
sidebar_position: 3
---
```

新增或删除文件后重新启动开发服务器。提交前运行 `corepack pnpm build`，[产物检查](scripts/check-site.mjs) 会核对公开页面、侧边栏、搜索索引、旧页面、锚点和站点互链。

## 发布

PR 只构建和检查。推送到 `main` 或在 Actions 中选择 `main` 手动运行 Docs Sync 时，工作流将 `website/build` 上传到 GitHub Pages。Pages 发布源使用 GitHub Actions，自定义域名和强制 HTTPS 由仓库的 Pages 设置管理。文档部署独立于 Go 项目的版本发布。
