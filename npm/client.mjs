import { execFileSync } from 'node:child_process';
import { createHash } from 'node:crypto';
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { setTimeout as wait } from 'node:timers/promises';
import { aliasSpec } from './layout.mjs';
import {
  ChannelError, RegistryPending, checkAudit, checkIdentity, checkVersion, checkWorkflow,
  githubRegistry, main, registry, requireMatch,
} from './publishing.mjs';

function isolated(fn) {
  const cwd = mkdtempSync(join(tmpdir(), 'mcbot-channel-'));
  try {
    writeFileSync(join(cwd, 'package.json'), '{"private":true}');
    const env = {
      PATH: process.env.PATH, HOME: cwd, USERPROFILE: cwd, TEMP: cwd, TMP: cwd, TMPDIR: cwd,
      npm_config_userconfig: join(cwd, 'user.npmrc'), npm_config_globalconfig: join(cwd, 'global.npmrc'),
      npm_config_registry: registry, npm_config_cache: join(cwd, 'cache'),
      npm_config_update_notifier: 'false', npm_config_ignore_scripts: 'true', npm_config_fetch_retries: '0',
    };
    if (process.platform === 'win32') Object.assign(env, {
      SystemRoot: process.env.SystemRoot, ComSpec: process.env.ComSpec, PATHEXT: process.env.PATHEXT,
      APPDATA: cwd, LOCALAPPDATA: cwd,
    });
    return fn(cwd, env);
  } finally {
    rmSync(cwd, { recursive: true, force: true, maxRetries: 4 });
  }
}

function npm(cwd, env, args, object) {
  try {
    return execFileSync(process.execPath, [process.env.npm_execpath, ...args], {
      env, cwd, stdio: ['ignore', 'pipe', 'pipe'], timeout: 180000, maxBuffer: 16 << 20,
    });
  } catch (error) {
    // 公共源可能先同步版本表，稍后才提供下载。只允许对此类只读安装失败重试。
    if (env.npm_config_registry === registry && args[0] === 'install' &&
        /\bnpm (?:error|ERR!) code (?:E404|ETARGET)\b/.test(String(error.stderr))) {
      throw new RegistryPending(`${object} 公共 npm 归档暂不可用，请检查传播状态`);
    }
    throw new ChannelError(`${object} npm ${args[0]} 失败，请检查源、权限、信任绑定和传播状态`);
  }
}

export function oidcEnvironment(env) {
  const keys = [
    'GITHUB_ACTIONS', 'GITHUB_SERVER_URL', 'GITHUB_REPOSITORY', 'GITHUB_REPOSITORY_ID',
    'GITHUB_REPOSITORY_OWNER_ID', 'GITHUB_WORKFLOW_REF', 'GITHUB_SHA', 'GITHUB_REF',
    'GITHUB_EVENT_NAME', 'GITHUB_RUN_ID', 'GITHUB_RUN_ATTEMPT', 'RUNNER_ENVIRONMENT',
    'ACTIONS_ID_TOKEN_REQUEST_URL', 'ACTIONS_ID_TOKEN_REQUEST_TOKEN',
  ];
  return Object.fromEntries(keys.map(key => [key, env[key]]));
}

export async function readPackage(url, name, headers = {}) {
  const signal = AbortSignal.timeout(30000);
  let metadata;
  try {
    const response = await fetch(url + name.replace('/', '%2f'), {
      headers, redirect: 'error', signal,
    });
    if (response.status === 404) return null;
    if (url === registry && [408, 429, 500, 502, 503, 504].includes(response.status)) {
      throw new RegistryPending(`${name} 公共 npm 暂不可用 HTTP ${response.status}`);
    }
    requireMatch(response.ok, `${name} 注册表读取失败 HTTP ${response.status}`);
    metadata = await response.json();
  } catch (error) {
    if (error instanceof ChannelError) throw error;
    if (url === registry && (error.name === 'TimeoutError' || signal.aborted)) {
      throw new RegistryPending(`${name} 读取公共 npm 超时`);
    }
    throw new ChannelError(`${name} 无法读取注册表`);
  }
  requireMatch(metadata?.name === name && metadata.versions && typeof metadata.versions === 'object',
    `${name} 注册表元数据无效`);
  return metadata;
}

export function installArgs(entries, auditOnly) {
  // 同一包名的多个版本会相互覆盖。按入口的精确别名安装，保留每个平台的锁记录和验签位置。
  const objects = entries.map(({ alias, pkg }) => alias === main
    ? `${main}@${pkg.version}` : `${alias}@${aliasSpec(pkg.version)}`);
  // 仅验签时把跨平台包同时安装为数据，不执行脚本或二进制。实际消费保留 npm 平台选择。
  return ['install', '--ignore-scripts', '--no-audit', '--no-fund', '--save-exact',
    auditOnly ? '--force' : '--include=optional', ...objects];
}

function install(entries, cwd, env, auditOnly) {
  npm(cwd, env, installArgs(entries, auditOnly), entries.map(e => e.pkg.version).join(' '));
  if (auditOnly) return JSON.parse(readFileSync(join(cwd, 'package-lock.json'))).packages;
}

export function checkLock(lock, entries, url) {
  for (const { alias, pkg, integrity } of entries) {
    const item = lock[`node_modules/${alias}`];
    requireMatch(item?.version === pkg.version && (item.name ?? alias) === pkg.name &&
      item.integrity === integrity && item.resolved?.startsWith(url),
      `${pkg.name}@${pkg.version} 安装结果与目标源或归档摘要不符`);
  }
}

export function publishArgs(entry, url) {
  // 显式指定 latest 会跳过 npm 自己的防回退检查。入口使用隔离环境的默认标签。
  const tags = entry.alias === main ? [] : ['--tag=' + entry.tag];
  const options = url === registry ? ['--access=public', '--provenance'] : [];
  return ['publish', entry.path, ...tags, ...options, '--ignore-scripts', '--registry=' + url];
}

export function publicClient(mode, revision) {
  if (mode === 'publish') checkIdentity(process.env, revision);
  return {
    read: name => readPackage(registry, name),
    validate: checkVersion,
    wait,
    publish(entry) {
      checkIdentity(process.env, revision);
      requireMatch(mode === 'publish' && readFileSync(entry.path).equals(entry.data),
        `${entry.pkg.name} 发布模式或归档内容变化`);
      isolated((cwd, env) => {
        Object.assign(env, oidcEnvironment(process.env));
        npm(cwd, env, publishArgs(entry, registry), `${main}@${entry.pkg.version}`);
      });
    },
    verify(entries) {
      isolated((cwd, env) => {
        checkLock(install(entries, cwd, env, true), entries, registry);
        const report = npm(cwd, env, ['audit', 'signatures', '--json', '--include-attestations'],
          entries.map(e => `${main}@${e.pkg.version}`).join(' '));
        checkAudit(entries, JSON.parse(report));
      });
    },
  };
}

function githubAuth(env, token) {
  env.npm_config_registry = githubRegistry;
  env.GITHUB_PACKAGES_TOKEN = token;
  // 文件仅包含作用域配置和环境变量名，由 npm 在子进程中展开。
  writeFileSync(env.npm_config_userconfig, readFileSync(new URL('github.npmrc', import.meta.url)), { mode: 0o600 });
}

export function githubClient(mode, revision, token) {
  if (mode === 'publish') checkWorkflow(process.env, revision, mode, 'github');
  requireMatch(token, 'GitHub Packages 需要当前任务的仓库身份');
  const read = name => readPackage(githubRegistry, name, { Authorization: `Bearer ${token}` });
  const validate = (entry, remote) => checkVersion(entry, remote, githubRegistry);
  return {
    read, validate, allowNew: true, visibilityMs: 3 * 60_000,
    wait,
    publish(entry) {
      checkWorkflow(process.env, revision, mode, 'github');
      requireMatch(mode === 'publish' && readFileSync(entry.path).equals(entry.data),
        `${entry.pkg.name} 发布模式或归档内容变化`);
      isolated((cwd, env) => {
        githubAuth(env, token);
        npm(cwd, env, publishArgs(entry, githubRegistry), `${main}@${entry.pkg.version}`);
      });
    },
    async verify(entries) {
      // 写入任务只确认发布后的远端摘要。安装与运行另用唯读任务，不能继承发布身份。
      if (mode === 'verify') {
        isolated((cwd, env) => {
          githubAuth(env, token);
          checkLock(install(entries, cwd, env, true), entries, githubRegistry);
        });
      } else {
        const metadata = await read(main);
        for (const entry of entries) validate(entry, metadata?.versions[entry.pkg.version]);
      }
    },
  };
}

// 消费端使用全新目录，实际从指定源解析可选依赖，安装身份不传给被测程序。
export function consume(packages, manifest, token) {
  isolated((cwd, env) => {
    if (token) githubAuth(env, token);
    install([packages.get(main)], cwd, env, false);
    checkInstallation(cwd, packages, manifest, env.npm_config_registry);
  });
}

export function checkInstallation(cwd, packages, manifest, url) {
  const wrapper = packages.get(main);
  const native = packages.get(`${main}-${process.platform}-${process.arch}`);
  const lock = JSON.parse(readFileSync(join(cwd, 'package-lock.json'))).packages;
  checkLock(lock, [wrapper, native], url);
  const dir = join(cwd, 'node_modules', main);
  const entry = join(dir, 'cli.cjs');
  const file = join(cwd, 'node_modules', native.alias, native.pkg.files[0]);
  const target = wrapper.pkg.mcbot.platforms[`${process.platform}-${process.arch}`];
  requireMatch(createHash('sha256').update(readFileSync(file)).digest('hex') === target.sha256,
    `${main}@${native.pkg.version} 安装的程序与发行清单不符`);
  const run = (args, input) => execFileSync(process.execPath, [entry, ...args], {
    cwd, env: { PATH: process.env.PATH, HOME: cwd, SystemRoot: process.env.SystemRoot },
    input, timeout: 30000, encoding: 'utf8', stdio: ['pipe', 'pipe', 'pipe'],
  });
  const info = JSON.parse(run(['version', '--json']));
  requireMatch(info.version === manifest.version && info.moduleVersion === manifest.version &&
    info.revision === manifest.revision && info.mcprotoVersion === manifest.mcprotoVersion &&
    info.build === 'release', '主包安装后的版本或依赖不符');
  const events = run(['-ipc'], '{"cmd":"ping"}\n{"cmd":"quit"}\n').trim().split(/\r?\n/);
  requireMatch(events.map(line => JSON.parse(line).event).join(',') === 'ready,pong,exiting', '主包 IPC 未通过');
  console.log(`- ${url} ${main}@${wrapper.pkg.version} ${native.alias} 全新安装和 IPC 通过`);
}
