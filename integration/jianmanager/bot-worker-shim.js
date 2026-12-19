#!/usr/bin/env node
/**
 * JianManager bot-worker 适配层 shim。
 *
 * Worker Node 以 `node <entry> --worker-epoch-generation=N` 形态 spawn
 * bot-worker 子进程；本 shim 是该入口的 Node 包装——exec mcbot 二进制、
 * 参数透传、stdin/stdout 三通直通（IPC 行协议零改动穿透）。
 *
 * 部署：JIANMANAGER_BOT_WORKER_PATH 指向本文件，
 *       MCBOT_BINARY 环境变量指定 mcbot 二进制路径（默认 PATH 解析）。
 */
import { spawn } from 'node:child_process'

const bin = process.env.MCBOT_BINARY || 'mcbot'
const child = spawn(bin, process.argv.slice(2), {
  stdio: ['pipe', 'pipe', 'inherit'],
})

process.stdin.pipe(child.stdin)
child.stdout.pipe(process.stdout)

child.on('error', (err) => {
  process.stderr.write(`mcbot spawn 失败: ${err.message}\n`)
  process.exit(1)
})
child.on('exit', (code) => process.exit(code ?? 1))
process.on('SIGTERM', () => child.kill('SIGTERM'))
process.on('SIGINT', () => child.kill('SIGINT'))
