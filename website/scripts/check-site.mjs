import assert from 'node:assert/strict'
import {readFileSync, readdirSync} from 'node:fs'
import {resolve, sep} from 'node:path'
import {load} from 'cheerio'

const read = file => readFileSync(file, 'utf8')
const site = JSON.parse(read('site.json'))
const pages = Object.values(site.nav).flat()
const home = 'https://' + site.name + '.wcpe.top'
const peer = 'https://' + site.peer + '.wcpe.top/'
const anchors = new Map()

// 这些文件名是旧站对外公开的地址。检查实际输出，避免仅在客户端路由中可用。
for (const [source, slug] of pages) {
  const route = slug === 'index' ? '/' : '/' + slug
  const $ = load(read('build/' + slug + '.html'))
  assert.equal($('link[rel="canonical"]').attr('href'), home + route, source)
  assert.equal($('article h1[id]').length, 1, source + ' 缺少一级标题锚点')
  assert.equal($('nav a[href="' + peer + '"]').length, 1, source + ' 缺少跨站导航')
  const ids = $('article [id]').map((_, el) => el.attribs.id).get()
  assert.equal(new Set(ids).size, ids.length, source + ' 存在重复锚点')
  anchors.set(route, new Set(ids))
}
assert.equal(anchors.size, pages.length, '文档路径重复')
assert(anchors.get('/').has(site.jump), '首页快速上手锚点不存在')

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
for (const file of readdirSync('build', {recursive: true})) {
  if (!/\.(html|js|css|json|xml)$/.test(file)) continue
  const content = read('build/' + file).replaceAll('\\\\', '/')
  assert(!content.includes(workspace), file + ' 含本机构建路径')
  assert(!content.includes('\0'), file + ' 含异常空字符，可能破坏中文标题和锚点')
  assert(!/wcpe\.github\.io\//i.test(content), file + ' 仍包含旧站入口')
}
console.log(site.name + ' 验证通过，' + pages.length + ' 页，' + indexes[1].documents.length + ' 个可搜索小节')
