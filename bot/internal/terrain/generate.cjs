// 使用与 mcproto 数据源相同的版本生成静态形状表。用法为 node generate.cjs <minecraft-data 目录> [--check]。
const fs = require('node:fs')
const path = require('node:path')
const { execFileSync } = require('node:child_process')
const dir = path.resolve(process.argv[2])
const data = require(dir)
if (require(path.join(dir, 'package.json')).version !== '3.117.0') throw new Error('需要 minecraft-data 3.117.0')
const out = ['// Code generated from PrismarineJS/minecraft-data (MIT) by generate.cjs. DO NOT EDIT.', 'package terrain']
const fluids = new Set(['water', 'bubble_column', 'lava', 'kelp', 'kelp_plant', 'seagrass', 'tall_seagrass'])
const shapes = new Map()
const patterns = new Map()
const protocols = new Map()
const versions = []

function encode(boxes) {
  if (!boxes.length) return 0
  const [x, y, z, right, top, far] = boxes[0]
  // 规则的平面直接用 1/16 格高度表示。部分宽度、悬空或多段形状保留原始碰撞盒。
  if (boxes.length === 1 && x === 0 && y === 0 && z === 0 && right === 1 && far === 1 &&
      Number.isInteger(top * 16) && top > 0 && top < 2) return top * 16
  const key = JSON.stringify(boxes)
  if (!shapes.has(key)) shapes.set(key, shapes.size + 33)
  return shapes.get(key)
}

// 只为已有独立碰撞数据的两个游戏版本系列生成表，协议号来自固定依赖的来源清单。
const moduleDir = execFileSync('go', ['list', '-mod=readonly', '-m', '-f', '{{.Dir}}', 'github.com/wcpe/mcproto'], {
  cwd: __dirname, env: { ...process.env, GOWORK: 'off' }, encoding: 'utf8'
}).trim()
const sources = JSON.parse(fs.readFileSync(path.join(moduleDir, 'data', 'sources.json'), 'utf8'))
for (const [keyProtocol, spec] of Object.entries(sources.protocols)) {
  if (!/^1\.(20|21)(\.|$)/.test(spec.gameVersion)) continue
  const protocol = Number(keyProtocol)
  const mc = data(protocol)
  if (mc.version.version !== protocol) throw new Error('缺少对应协议')
  const ranges = []
  let n = 0
  for (const b of mc.blocksArray) {
    const ids = mc.blockCollisionShapes.blocks[b.name]
    const values = []
    for (let state = b.minStateId; state <= b.maxStateId; state++) {
      if (n++ !== state) throw new Error('状态编号不连续')
      const id = Array.isArray(ids) ? ids[state - b.minStateId] : ids
      values.push(fluids.has(b.name) ? 32 : encode(mc.blockCollisionShapes.shapes[id]))
    }
    // 同朝向楼梯、栅栏等只存一次连续状态序列，不为每一种材料重复记录。
    if (values.every(v => v === 16)) continue
    const key = values.join(',')
    if (!patterns.has(key)) patterns.set(key, patterns.size)
    const last = ranges.at(-1)
    if (last && last[1] + 1 === b.minStateId && last[2] === patterns.get(key)) last[1] = b.maxStateId
    else ranges.push([b.minStateId, b.maxStateId, patterns.get(key)])
  }
  const key = JSON.stringify([n, ranges])
  if (!protocols.has(key)) {
    const name = 'lookup' + protocol
    protocols.set(key, name)
    out.push('var ' + name + ' = heightTable(' + n + ', []span{')
    for (let j = 0; j < ranges.length; j += 6) out.push(ranges.slice(j, j + 6).map(r => '{' + r.join(',') + '},').join(''))
    out.push('})')
  }
  versions.push(protocol + ":" + protocols.get(key))
}
out.push('var versions = map[int32]func() []uint16{' + versions.join(',') + '}')
out.push('var patterns = [...][]uint16{')
for (const p of patterns.keys()) out.push('{' + p + '},')
out.push('}', 'var shapes = [...][]Box{')
for (const key of shapes.keys()) out.push(key.replaceAll('[', '{').replaceAll(']', '}') + ',')
out.push('}')
const buf = execFileSync('gofmt', { input: out.join('\n') + '\n' })
const f = path.join(__dirname, 'tables_gen.go')
if (process.argv.includes('--check')) {
  if (!buf.equals(fs.readFileSync(f))) throw new Error('碰撞表过期')
} else fs.writeFileSync(f, buf)
