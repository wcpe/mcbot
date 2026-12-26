#!/usr/bin/env node
'use strict';

const { spawn } = require('node:child_process');
const { createHash } = require('node:crypto');
const fs = require('node:fs');
const path = require('node:path');
const pkg = require('./package.json');
const target = `${process.platform}-${process.arch}`;
const name = `${pkg.name}-${target}`;

// 只将启动器自己构造的诊断原样写入标准错误。
class LauncherError extends Error {}

function executable() {
  const asset = pkg.mcbot.platforms[target];
  if (!asset) throw new LauncherError(`不支持平台 ${target}，请检查系统与 Node.js 架构`);

  // 只查找本次安装的依赖树，避免 NODE_PATH 或 PATH 中的旧版本掩盖缺包。
  const dir = module.paths.map(base => path.join(base, name))
    .find(base => fs.existsSync(path.join(base, 'package.json')));
  if (!dir) {
    const registry = pkg.publishConfig.registry;
    const access = registry === 'https://npm.pkg.github.com/' ? 'read:packages 权限和仓库访问授权' : '包源和读取权限';
    throw new LauncherError(`缺少 ${name}@${pkg.version}，请确认 ${registry} 的${access}，并用 --include=optional 重新安装`);
  }
  const dep = JSON.parse(fs.readFileSync(path.join(dir, 'package.json'), 'utf8'));
  if (dep.name !== name || dep.version !== pkg.version || dep.mcbot?.revision !== pkg.mcbot.revision) {
    throw new LauncherError(`${name} 版本或修订不匹配，需要 ${pkg.version}，请重新安装`);
  }
  if (dep.publishConfig?.registry !== pkg.publishConfig.registry) {
    throw new LauncherError(`${name} 与主包的目标注册表不一致，请核对 @wcpe 源和项目锁文件`);
  }

  const file = path.join(dir, asset.file);
  const st = fs.lstatSync(file);
  if (!st.isFile() || st.size !== asset.size ||
      createHash('sha256').update(fs.readFileSync(file)).digest('hex') !== asset.sha256) {
    throw new LauncherError(`${name} 文件校验失败，请从原注册表重新安装`);
  }
  fs.accessSync(file, fs.constants.X_OK);
  return file;
}

function run(file) {
  const args = process.argv.slice(2);
  // POSIX 上直接接管当前 PID，保留管道、终端和信号语义。
  if (process.platform !== 'win32' && typeof process.execve === 'function') {
    process.execve(file, [file, ...args], process.env);
    return;
  }
  const child = spawn(file, args, { stdio: 'inherit' });
  const handlers = new Map();
  for (const signal of ['SIGINT', 'SIGTERM', 'SIGHUP']) {
    const forward = () => child.kill(signal);
    handlers.set(signal, forward);
    process.on(signal, forward);
  }
  child.on('error', fail);
  child.on('exit', (code, signal) => {
    for (const [name, handler] of handlers) process.off(name, handler);
    if (signal) process.kill(process.pid, signal);
    else process.exitCode = code;
  });
}

function fail(error) {
  // 文件系统错误常含绝对路径，JSON 解析错误也可能包含原文。
  const message = error instanceof LauncherError ? error.message
    : `无法读取或启动 ${name}（${error.code || '包内容异常'}），请检查文件权限并用 --include=optional 重新安装`;
  console.error('mcbot: ' + message);
  process.exitCode = 1;
}

try {
  run(executable());
} catch (error) {
  fail(error);
}
