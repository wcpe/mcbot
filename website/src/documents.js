const fs = require('node:fs')
const path = require('node:path')
const site = require('../site.json')

const root = path.resolve(__dirname, '../..')

// 只收录公开指南和明确指定的仓库入口。下划线、隐藏目录与代理说明不参与发布。
function guides(dir) {
  return fs.readdirSync(path.join(root, dir), {withFileTypes: true}).flatMap(entry => {
    if (/^[._]/.test(entry.name) || /^(AGENTS|CLAUDE)\.md$/i.test(entry.name)) return []
    const source = dir + '/' + entry.name
    // 已发布的 npm 包仍指向此 GitHub 入口，文档站只收录迁移后的完整指南。
    if (source === 'docs/distribution.md') return []
    if (entry.isDirectory()) return guides(source)
    return entry.isFile() && source.endsWith('.md') ? [source] : []
  })
}

const sources = [...guides('docs'), ...Object.keys(site.external)]
const published = new Set(sources)

function sourcePath(filePath) {
  return path.relative(root, filePath).split(path.sep).join('/')
}

// 仓库入口还供 GitHub 和包管理器展示，站点元数据只在构建时补入。
async function parseFrontMatter(params) {
  const result = await params.defaultParseFrontMatter(params)
  const extra = site.external[sourcePath(params.filePath)]
  if (extra) {
    result.frontMatter.slug = extra.slug
    result.frontMatter.sidebar_label = extra.label
    result.frontMatter.sidebar_position = extra.position
  }
  return result
}

// 将仓库入口放入对应分类。不同目录的 README 在同一分类里需要独立文件名。
function sidebarItemsGenerator({defaultSidebarItemsGenerator, docs, ...options}) {
  const entries = docs.map(doc => {
    const extra = site.external[doc.id + '.md']
    if (!extra) return doc
    return {
      ...doc,
      sourceDirName: path.posix.join('docs', extra.category),
      source: '_external-' + doc.id.replaceAll('/', '-') + '.md',
    }
  })
  return defaultSidebarItemsGenerator({...options, docs: entries})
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
          if (!published.has(relative)) {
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

module.exports = {sources, parseFrontMatter, sidebarItemsGenerator, repositoryLinks}
