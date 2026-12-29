import assert from 'node:assert/strict';
import { execFile, spawn } from 'node:child_process';
import { createHash, randomUUID } from 'node:crypto';
import { once } from 'node:events';
import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, statSync, writeFileSync } from 'node:fs';
import { dirname, join, resolve } from 'node:path';
import { createInterface } from 'node:readline';
import test from 'node:test';
import { parseArgs, promisify } from 'node:util';
import { checkInstallation, checkLock, installArgs } from '../client.mjs';
import { archives } from '../archives.mjs';
import { registry } from './registry.mjs';

const exec = promisify(execFile);
const { values } = parseArgs({ options: {
  dir: { type: 'string', default: 'dist' },
  packs: { type: 'string', default: '.tmp/npm' },
  github: { type: 'string' },
} });
const base = process.env.INIT_CWD || process.cwd();
const manifest = JSON.parse(readFileSync(resolve(base, values.dir, 'manifest.json')));
const version = manifest.version.slice(1);
// 恢复历史发布时，渠道测试使用当前脚本配合旧二进制。0.0.0 是本次 PR 的测试版本。
const [major, minor, patch] = version.split('.').map(Number);
const legacyExit = version !== '0.0.0' && major === 0 && (minor < 26 || (minor === 26 && patch === 0));
const name = '@wcpe/mcbot';
const spec = `${name}@${version}`;
const target = `${process.platform}-${process.arch}`;
const platform = `${name}-${target}`;
const nativeVersion = `${version}-${target}`;
const npm = process.env.npm_execpath;
const npx = join(dirname(npm), 'npx-cli.js');
const win = process.platform === 'win32';
const packages = archives(resolve(base, values.packs), manifest);

// 单独的 HOME、全局前缀、缓存和配置，不继承开发机的注册表、凭据或已安装的包。
function sandbox(t, registryURL) {
  const parent = process.env.MC_TEST_WORK || resolve(base, '.tmp');
  mkdirSync(parent, { recursive: true });
  const cwd = mkdtempSync(join(parent, 'npm test '));
  t.after(() => rmSync(cwd, { recursive: true, force: true, maxRetries: 4 }));
  writeFileSync(join(cwd, 'package.json'), '{"private":true}');
  const prefix = join(cwd, 'prefix');
  const env = {
    PATH: process.env.PATH, HOME: cwd, USERPROFILE: cwd, TEMP: cwd, TMP: cwd, TMPDIR: cwd,
    npm_config_cache: join(cwd, 'cache'), npm_config_prefix: prefix,
    npm_config_userconfig: join(cwd, 'user.npmrc'), npm_config_globalconfig: join(cwd, 'global.npmrc'),
    npm_config_registry: registryURL, npm_config_audit: 'false', npm_config_fund: 'false',
    npm_config_update_notifier: 'false', npm_config_fetch_retries: '0', npm_config_ignore_scripts: 'true',
  };
  if (win) Object.assign(env, {
    SystemRoot: process.env.SystemRoot, ComSpec: process.env.ComSpec, PATHEXT: process.env.PATHEXT,
    APPDATA: cwd, LOCALAPPDATA: cwd,
  });
  const options = { cwd, env, timeout: 60000, windowsHide: true };
  const node = (...args) => exec(process.execPath, args, options);
  return { cwd, prefix, options, node };
}

function checkVersion({ stdout, stderr }) {
  assert.equal(stderr, '');
  const info = JSON.parse(stdout);
  assert.equal(info.version, manifest.version);
  assert.equal(info.revision, manifest.revision);
  assert.equal(info.mcprotoVersion, manifest.mcprotoVersion);
  assert.equal(info.build, 'release');
  const asset = manifest.assets.find(a => a.goos === info.goos && a.goarch === info.goarch);
  assert.equal(asset.npmOS, process.platform);
  assert.equal(asset.npmCPU, process.arch);
}

async function interactive(cli, options, signal) {
  const child = spawn(process.execPath, [cli, '-ipc', '-metrics', '带 空格.jsonl'], options);
  const closed = once(child, 'close');
  const lines = createInterface({ input: child.stdout })[Symbol.asyncIterator]();
  const event = async () => {
    const { value, done } = await lines.next();
    assert.ok(!done, '未收到预期的 IPC 事件，输出流已关闭');
    return JSON.parse(value);
  };
  try {
    assert.equal((await event()).event, 'ready');
    assert.ok(existsSync(join(options.cwd, '带 空格.jsonl')));
    child.stdin.write('{"cmd":"ping"}\n');
    assert.equal((await event()).event, 'pong');
    if (signal) child.kill(signal);
    else child.stdin.end('{"cmd":"quit"}\n');
    if (signal && legacyExit) {
      assert.deepEqual(await closed, [null, signal]);
      return;
    }
    // 捕获信号后应交付最后一行，再以约定的数字状态退出，不能被信号直接杀死。
    const last = await event();
    assert.equal(last.event, 'exiting');
    assert.equal(last.reason, signal ? signal.toLowerCase() : 'quit');
    assert.ok((await lines.next()).done, 'exiting 后仍有输出');
    const status = signal ? { SIGINT: 130, SIGTERM: 143 }[signal] : 0;
    assert.deepEqual(await closed, [status, null]);
  } finally {
    child.stdin.destroy();
    if (child.exitCode === null && !child.signalCode) child.kill('SIGKILL');
  }
}

test('固定版本全局安装、项目内安装和 npx 从三个冷缓存启动', async t => {
  const reg = await registry(t, packages);
  for (const mode of ['global', 'local', 'npx']) {
    await t.test(mode, async t => {
      const { node, prefix, options, cwd } = sandbox(t, reg.url);
      reg.tarballs.length = 0;
      if (mode === 'npx') {
        checkVersion(await node(npx, '--yes', spec, 'version', '--json'));
      } else {
        const global = mode === 'global';
        await node(npm, 'install', global ? '--global' : '--save-exact', spec);
        if (!global) checkInstallation(cwd, packages, manifest, reg.url);
        const bin = global ? (win ? prefix : join(prefix, 'bin')) : join(cwd, 'node_modules', '.bin');
        const cmd = join(bin, win ? 'mcbot.cmd' : 'mcbot');
        assert.ok(existsSync(cmd));
        checkVersion(win
          ? await exec(process.env.ComSpec, ['/d', '/c', 'mcbot.cmd version --json'],
            { ...options, env: { ...options.env, PATH: [bin, dirname(process.execPath)].join(';') } })
          : await exec(cmd, ['version', '--json'], options));
      }
      assert.deepEqual(reg.tarballs.sort(), [version, nativeVersion].sort());
      assert.deepEqual([...new Set(reg.requests)], [name]);
      if (mode === 'local') {
        reg.tarballs.length = 0;
        await node(npm, 'ci', '--cache', join(cwd, 'ci-cache'));
        checkInstallation(cwd, packages, manifest, reg.url);
        assert.deepEqual(reg.tarballs.sort(), [version, nativeVersion].sort());
      }
    });
  }
});

test('默认入口与别名锁定同源完整版本，升级不会把平台版本当作入口', async t => {
  const reg = await registry(t, packages);
  const { node, cwd } = sandbox(t, reg.url);
  await node(npm, 'install', '--save-exact', name);
  await node(npm, 'update', name, '--prefer-online');
  checkInstallation(cwd, packages, manifest, reg.url);
  assert.deepEqual([...new Set(reg.requests)], [name]);
  const lock = JSON.parse(readFileSync(join(cwd, 'package-lock.json'))).packages;
  for (const [alias, { pkg }] of packages) {
    const item = lock['node_modules/' + alias];
    assert.equal(pkg.name, name);
    assert.equal(item.name ?? alias, name);
    assert.equal(item.version, alias === name ? version : version + alias.slice(name.length));
  }
});

test('验签安装保留同名的全部平台版本，逐个核对归档与锁记录', async t => {
  const reg = await registry(t, packages);
  const list = [...packages.values()];
  for (const entries of [list.slice(0, -1), list]) {
    reg.tarballs.length = 0;
    const { cwd, node } = sandbox(t, reg.url);
    await node(npm, ...installArgs(entries, true));
    const lock = JSON.parse(readFileSync(join(cwd, 'package-lock.json'))).packages;
    checkLock(lock, entries, reg.url);
    assert.deepEqual(reg.tarballs.sort(), entries.map(e => e.pkg.version).sort());
    for (const { alias, pkg } of entries) {
      const installed = JSON.parse(readFileSync(join(cwd, 'node_modules', alias, 'package.json')));
      assert.equal(installed.name, name);
      assert.equal(installed.version, pkg.version);
    }
  }
  assert.deepEqual([...new Set(reg.requests)], [name]);
});

// 在隔离注册表按 macOS 目标安装。只核对实际下载、锁文件及程序字节，不启动异平台程序。
function checkMacPackages(channel, entries) {
  for (const cpu of ['x64', 'arm64']) {
    test(`${channel} 选择并校验 macOS ${cpu} 交叉编译版本`, async t => {
      const reg = await registry(t, entries);
      const { node, cwd } = sandbox(t, reg.url);
      await node(npm, 'install', '--save-exact', '--include=optional', '--os=darwin', '--cpu=' + cpu, spec);
      const alias = `${name}-darwin-${cpu}`;
      const asset = manifest.assets.find(a => a.goos === 'darwin' && a.goarch === (cpu === 'x64' ? 'amd64' : 'arm64'));
      assert.ok(asset, '清单缺少 macOS 程序');
      assert.deepEqual(reg.tarballs.sort(), [version, `${version}-darwin-${cpu}`].sort());
      assert.deepEqual([...new Set(reg.requests)], [name]);
      const lock = JSON.parse(readFileSync(join(cwd, 'package-lock.json'))).packages;
      checkLock(lock, [entries.get(name), entries.get(alias)], reg.url);
      const file = join(cwd, 'node_modules', alias, asset.file);
      const data = readFileSync(file);
      assert.equal(data.length, asset.size);
      assert.equal(createHash('sha256').update(data).digest('hex'), asset.sha256);
      if (!win) assert.ok(statSync(file).mode & 0o111, 'macOS 文件缺少执行权限');
    });
  }
}

checkMacPackages('npm', packages);

test('交互式 IPC、参数、错误退出及异常依赖', async t => {
  const reg = await registry(t, packages);
  const { cwd, node, options } = sandbox(t, reg.url);
  await node(npm, 'install', spec);
  const cli = join(cwd, 'node_modules', name, 'cli.cjs');
  await interactive(cli, options);
  // Windows 的 TerminateProcess 没有 POSIX 信号语义，控制台中断另行验证。
  if (!win) {
    for (const sig of ['SIGINT', 'SIGTERM']) await interactive(cli, options, sig);
  }
  const invalid = 'bad protocol';
  await assert.rejects(node(cli, '-protocol', invalid), e =>
    e.code === 2 && !e.stdout && (legacyExit ? e.stderr.includes(invalid)
      : e.stderr.startsWith('game_protocol_unsupported ') && !e.stderr.includes(invalid)));
  await assert.rejects(node('-e', "Object.defineProperty(process,'arch',{value:'unknown'});require(process.argv[1])", cli),
    e => e.code === 1 && e.stderr.includes('不支持平台'));

  const dir = join(cwd, 'node_modules', platform);
  const metadata = join(dir, 'package.json');
  const pkg = JSON.parse(readFileSync(metadata));
  assert.equal(pkg.name, name);
  assert.equal(pkg.version, nativeVersion);
  for (const change of [
    { name: platform }, { name: platform, version }, { version }, { version: version + '-wrong-cpu' },
    { os: ['other'] }, { cpu: ['other'] }, { mcbot: { revision: 'other' } },
  ]) {
    writeFileSync(metadata, JSON.stringify({ ...pkg, ...change }));
    await assert.rejects(node(cli, '--version'), /版本或修订不匹配/);
  }
  writeFileSync(metadata, JSON.stringify(pkg));
  const file = join(dir, pkg.files[0]);
  const data = readFileSync(file);
  data[data.length - 1] ^= 1;
  writeFileSync(file, data);
  await assert.rejects(node(cli, '--version'), /文件校验失败/);

  // 原生文件遗失或包元数据损坏时，诊断不能带出本机路径或文件内容。
  rmSync(file);
  const safeFailure = e => e.code === 1 && !e.stdout && e.stderr.includes(platform) &&
    e.stderr.includes('--include=optional') && !e.stderr.includes(cwd) && !e.stderr.includes('broken-metadata');
  await assert.rejects(node(cli, '--version'), e => safeFailure(e) && e.stderr.includes('ENOENT'));
  writeFileSync(metadata, 'broken-metadata');
  await assert.rejects(node(cli, '--version'), safeFailure);
});

test('禁用可选依赖时明确报错', async t => {
  const reg = await registry(t, packages);
  const { cwd, node } = sandbox(t, reg.url);
  await node(npm, 'install', '--omit=optional', spec);
  await assert.rejects(node(join(cwd, 'node_modules', name, 'cli.cjs'), '--version'), e =>
    e.code === 1 && e.stderr.includes(platform) &&
    /版本或修订不匹配|--include=optional/.test(e.stderr) && !e.stdout);
});

if (values.github) {
  const github = archives(resolve(base, values.github), manifest, 'github');
  checkMacPackages('GitHub Packages', github);
  const template = readFileSync(new URL('../github.npmrc', import.meta.url), 'utf8');
  // 默认源也提供同名同版本的全部包。只要请求落到默认源，哪怕安装成功也不通过。
  for (const mode of ['正常安装', '没有读取权限', '缺少平台包']) {
    test(`GitHub Packages 独立源：${mode}`, async t => {
      const fallback = await registry(t, packages);
      const token = randomUUID();
      const visible = new Map(github);
      if (mode === '缺少平台包') visible.delete(platform);
      const selected = await registry(t, visible, token);
      const { cwd, node, options } = sandbox(t, fallback.url);
      const config = template.replace('https://npm.pkg.github.com/', selected.url)
        .replace('//npm.pkg.github.com/', selected.url.slice('http:'.length));
      assert.equal(config.split(/\r?\n/)[0], `@wcpe:registry=${selected.url}`);
      writeFileSync(join(cwd, '.npmrc'), config);
      if (mode !== '没有读取权限') options.env.GITHUB_PACKAGES_TOKEN = token;
      const install = node(npm, 'install', '--save-exact', spec);
      if (mode === '没有读取权限') {
        await assert.rejects(install, e => e.stderr.includes('E403'));
        assert.ok(selected.requests.includes(name));
        assert.deepEqual(selected.tarballs, []);
      } else {
        await install;
        const cli = join(cwd, 'node_modules', name, 'cli.cjs');
        if (mode === '缺少平台包') {
          // npm 允许丢弃安装失败的可选依赖，启动器必须明确拒绝。
          assert.deepEqual([...new Set(selected.requests)], [name]);
          assert.ok(!selected.tarballs.includes(nativeVersion));
          await assert.rejects(node(cli, '--version'), e =>
            e.code === 1 && e.stderr.includes(platform) &&
            /版本或修订不匹配|read:packages|--include=optional/.test(e.stderr));
        } else {
          checkVersion(await node(npm, 'exec', '--offline', '--no', '--', 'mcbot', 'version', '--json'));
          assert.deepEqual(selected.tarballs.sort(), [version, nativeVersion].sort());
          assert.deepEqual([...new Set(selected.requests)], [name]);
          checkInstallation(cwd, github, manifest, selected.url);
          const lock = JSON.parse(readFileSync(join(cwd, 'package-lock.json')));
          for (const [key, entry] of Object.entries(lock.packages)) {
            if (key) assert.equal(new URL(entry.resolved).origin, new URL(selected.url).origin);
          }
          // 同版同摘要也不能混用不同源的包元数据。
          writeFileSync(join(cwd, 'node_modules', platform, 'package.json'),
            JSON.stringify(packages.get(platform).pkg));
          await assert.rejects(node(cli, '--version'), /目标注册表不一致/);
        }
      }
      assert.deepEqual(fallback.requests, []);
    });
  }
}
