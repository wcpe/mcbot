const fs = require('node:fs')
const path = require('node:path')
const site = require('../site.json')

const root = path.resolve(__dirname, '../..')
const pages = Object.values(site.nav).flat()
const sources = pages.map(([source]) => source)
const routes = new Map(pages.map(([source, slug]) => [source, slug === 'index' ? '/' : '/' + slug]))

// 只发布清单里的 Markdown，新增指南漏登时仍然阻止部署。
for (const name of fs.readdirSync(path.join(root, 'docs'))) {
  if (name.endsWith('.md') && !routes.has('docs/' + name)) {
    throw new Error('请在 website/site.json 登记 docs/' + name)
  }
}

function sourcePath(filePath) {
  return path.relative(root, filePath).split(path.sep).join('/')
}

// 旧地址由清单决定，Markdown 不需要添加专用于站点的元数据。
async function parseFrontMatter(params) {
  const result = await params.defaultParseFrontMatter(params)
  const slug = routes.get(sourcePath(params.filePath))
  if (slug) result.frontMatter.slug = slug
  return result
}

function repositoryLinks() {
  return (tree, file) => {
    const source = sourcePath(file.path)
    if (source === 'README.md') {
      // 首页的导航和徽章由站点页头代替。
      tree.children = tree.children.filter(node => {
        if (node.type !== 'paragraph') return true
        const first = node.children[0]
        return first.type !== 'link' ||
          (first.children[0]?.type !== 'image' && first.children[0]?.value !== '中文文档')
      })
    }

    function visit(node) {
      if (node.type === 'link' || node.type === 'definition') {
        const href = node.url
        if (!/^(?:[a-z]+:|\/|#)/i.test(href)) {
          const [pathname, fragment] = href.split('#')
          const target = path.resolve(path.dirname(file.path), decodeURIComponent(pathname))
          const relative = sourcePath(target)
          if (relative.startsWith('..') || path.isAbsolute(relative) || !fs.existsSync(target)) {
            throw new Error(source + ' 链接不存在或指向仓库外部：' + href)
          }
          // 文档间链接交给 Docusaurus 校验。源码和未收录的文件只链接到仓库。
          if (!routes.has(relative)) {
            const kind = fs.statSync(target).isDirectory() ? 'tree' : 'blob'
            node.url = 'https://github.com/wcpe/' + site.name + '/' + kind + '/main/' +
              relative.split('/').map(encodeURIComponent).join('/') + (fragment ? '#' + fragment : '')
          }
        }
      }
      node.children?.forEach(visit)
    }
    visit(tree)
  }
}

module.exports = {sources, parseFrontMatter, repositoryLinks}
