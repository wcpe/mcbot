# 文档站维护

站点直接读取仓库中的 Markdown。[Docs Sync](../.github/workflows/docs-sync.yml) 在相关 PR 中构建并检查链接，合并到 `main` 后由 GitHub Pages 部署。可在 Actions 里选择 `main` 手动重建。PR 没有部署权限，文档同步不会触发版本发布。

## 添加页面

1. 编辑原文。新增指南放在 `docs/`，使用一个置顶一级标题。站内链接仍然按 Markdown 源文件的相对位置填写。
2. 在 [site.json](site.json) 的 `nav` 中登记源路径、页面名和导航名称。例如 `["docs/cli.md", "cli", "命令行参考"]`。页面名不含扩展名，应保持稳定。若新增的源目录不在工作流路径中，同时更新 `pull_request` 和 `push` 的路径过滤。
3. 运行构建，核对导航、代码块和搜索结果。未登记的顶层指南、缺失的相对路径或站内锚点都会使构建失败。仅登记的页面及其搜索文字会公开，源码链接仍指向 GitHub。请勿在页面中填写凭据或真实环境信息。

## 本地预览

在仓库根目录使用 Python 3.13，依赖与输出均放在 `.tmp/`。下面是 Bash 示例。

```bash
python3 -m venv .tmp/docs-env
.tmp/docs-env/bin/python -m pip install --require-hashes --only-binary=:all: -r website/requirements.txt
.tmp/docs-env/bin/python website/build.py
.tmp/docs-env/bin/python -m http.server 8000 --bind 127.0.0.1 --directory .tmp/site
```

Windows PowerShell 使用以下命令。

```powershell
python -m venv .tmp/docs-env
$python = '.tmp/docs-env/Scripts/python.exe'
& $python -m pip install --require-hashes --only-binary=:all: -r website/requirements.txt
& $python website/build.py
& $python -m http.server 8000 --bind 127.0.0.1 --directory .tmp/site
```

浏览器访问 `http://127.0.0.1:8000/`。修改源文件后重新构建并刷新。只提交源文件，禁止提交生成的站点目录和本地环境。

## 部署与域名

Pages 的发布源选择 GitHub Actions，`github-pages` 环境只允许 `main`。构建任务只读，部署任务使用 Pages 和 OIDC 权限，直接上传静态站点。站内使用相对链接，兼容项目子路径和独立域名。自定义域名由仓库 Pages 设置和 DNS 管理，切换后检查证书、强制 HTTPS 及原有入口跳转。参阅 [GitHub Pages 工作流](https://docs.github.com/en/pages/getting-started-with-github-pages/using-custom-workflows-with-github-pages)和[自定义域名](https://docs.github.com/en/pages/configuring-a-custom-domain-for-your-github-pages-site/managing-a-custom-domain-for-your-github-pages-site)。
