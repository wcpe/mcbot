import assert from 'node:assert/strict'
import {readFileSync, readdirSync} from 'node:fs'
import {resolve, sep} from 'node:path'
import {load} from 'cheerio'
import documents from '../src/documents.js'

const read = file => readFileSync(file, 'utf8')
const site = JSON.parse(read('site.json'))
const {sources} = documents
const home = 'https://' + site.name + '.wcpe.top'
const peer = 'https://' + site.peer + '.wcpe.top/'
const anchors = new Map()

// 这是旧站的兼容性断言，新增指南无需在此登记。
const legacy = [
  'actions', 'changelog', 'cli', 'conduct', 'container', 'contents',
  'contributing', 'conventions', 'dependencies', 'distribution', 'index', 'installation',
  'ipc', 'npm', 'publishing', 'security', 'support',
]
const published = new Set()
const files = readdirSync('build', {recursive: true}).map(file => file.split(sep).join('/'))
const edit = 'https://github.com/wcpe/' + site.name + '/edit/main/'
for (const file of files) {
  if (!file.endsWith('.html') || ['404.html', 'search.html'].includes(file)) continue
  const route = file === 'index.html' ? '/' : '/' + file.slice(0, -5)
  const $ = load(read('build/' + file))
  const href = $('a[href^="' + edit + '"]').attr('href')
  assert(href, file + ' 缺少源文件链接')
  const source = decodeURIComponent(href.slice(edit.length))
  assert(!published.has(source), source + ' 重复发布')
  published.add(source)
  assert.equal($('link[rel="canonical"]').attr('href'), home + route, source)
  assert.equal($('article h1[id]').length, 1, source + ' 缺少一级标题锚点')
  assert.equal($('nav a[href="' + peer + '"]').length, 1, source + ' 缺少跨站导航')
  const ids = $('article [id]').map((_, el) => el.attribs.id).get()
  assert.equal(new Set(ids).size, ids.length, source + ' 存在重复锚点')
  anchors.set(route, new Set(ids))
}
assert.deepEqual(published, new Set(sources), '公开文档与构建页面不一致')
for (const slug of legacy) assert(files.includes(slug + '.html'), '旧页面丢失 ' + slug)
const homePage = load(read('build/index.html'))
// 无首页的分类按钮在静态 HTML 中借用首篇文章的网址，不能当作重复的文档入口。
const links = homePage('.theme-doc-sidebar-menu a[href^="/"]:not([role="button"])')
  .map((_, el) => el.attribs.href).get()
assert.deepEqual(new Set(links), new Set(anchors.keys()), '侧边栏未覆盖全部页面')
assert.equal(links.length, anchors.size, '侧边栏出现重复页面')
assert(anchors.get('/').has(site.jump), '首页快速上手锚点不存在')

// 旧版 npm README 直接指向 GitHub 文件，新版使用不随仓库目录变化的站点地址。
const entry = read('../docs/distribution.md')
const packagesURL = home + '/distribution#github-packages'
assert.match(entry, /^## GitHub Packages\s*$/m, '旧版 npm 入口缺少 GitHub Packages 标题')
assert(entry.includes('](releases/distribution.md#github-packages)'), '旧版 npm 入口缺少仓库指南链接')
assert(!published.has('docs/distribution.md'), '兼容入口不应重复收录')
assert(published.has('docs/releases/distribution.md'), '缺少完整发行指南')
assert(anchors.get('/distribution').has('github-packages'), '发行指南缺少 GitHub Packages 小节')
for (const text of [entry, read('../npm/README.md')]) {
  assert(text.includes('](' + packagesURL + ')'), 'npm 安装说明缺少稳定的站点链接')
}

// 断链检查不会涵盖搜索插件异步生成的索引，单独检查每条记录的页面和锚点。
const indexes = JSON.parse(read('build/search-index.json'))
const indexed = new Set(indexes[0].documents.map(doc => doc.u))
assert.deepEqual(indexed, new Set(anchors.keys()), '搜索收录范围与导航不一致')
for (const {documents} of indexes) {
  for (const {u, h} of documents) {
    assert(anchors.has(u), '无效搜索页面 ' + u)
    if (h) assert(anchors.get(u).has(decodeURIComponent(h.slice(1))), '无效搜索锚点 ' + u + h)
  }
}

// 防止插件配置把构建机目录写入对外发布的 JS 或索引。
const workspace = resolve('..').split(sep).join('/')
for (const file of files) {
  if (!/\.(html|js|css|json|xml)$/.test(file)) continue
  const content = read('build/' + file).replaceAll('\\\\', '/')
  assert(!content.includes(workspace), file + ' 含本机构建路径')
  assert(!content.includes('\0'), file + ' 含异常空字符，可能破坏中文标题和锚点')
  assert(!/wcpe\.github\.io\//i.test(content), file + ' 仍包含旧站入口')
}
console.log(site.name + ' 验证通过，' + published.size + ' 页，' + indexes[1].documents.length + ' 个可搜索小节')
