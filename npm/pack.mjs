// 维护者入口。只打本地包，版本和平台均由同一份发行清单决定。
import { execFileSync } from 'node:child_process';
import { createHash } from 'node:crypto';
import {
  chmodSync, copyFileSync, existsSync, mkdirSync, mkdtempSync, readdirSync, readFileSync,
  renameSync, rmSync, writeFileSync,
} from 'node:fs';
import { dirname, join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import { parseArgs } from 'node:util';
import { aliasSpec, layout, main } from './layout.mjs';

const here = dirname(fileURLToPath(import.meta.url));
const base = process.env.INIT_CWD || process.cwd();
const { values } = parseArgs({ options: {
  dir: { type: 'string', default: 'dist' },
  out: { type: 'string' },
  registry: { type: 'string', default: 'npm' },
  version: { type: 'string' },
  revision: { type: 'string' },
} });
const dist = resolve(base, values.dir);
// 发布目标由维护者显式选择，不继承开发机的默认注册表或访问级别。
const destinations = new Map([
  ['npm', { registry: 'https://registry.npmjs.org/', access: 'public' }],
  ['github', { registry: 'https://npm.pkg.github.com/' }],
]);
const publishConfig = destinations.get(values.registry);
if (!publishConfig) throw new Error('--registry 仅支持 npm 或 github');
const output = resolve(base, values.out || join('.tmp', values.registry));
const npm = process.env.npm_execpath;
if (!npm) throw new Error('请使用 npm --prefix npm run pack:cli');

function verify() {
  const args = ['run', '-mod=readonly', './internal/release', 'verify', '-dir', dist];
  if (values.version) args.push('-version', values.version);
  if (values.revision) args.push('-revision', values.revision);
  const path = join(dist, 'manifest.json');
  const raw = readFileSync(path);
  execFileSync('go', args, {
    cwd: join(here, '..'), env: { ...process.env, GOWORK: 'off' }, stdio: 'inherit',
  });
  if (!raw.equals(readFileSync(path))) throw new Error('校验期间清单已变化');
  return JSON.parse(raw);
}

function prepare(root, manifest) {
  const release = manifest.version.slice(1);
  const common = {
    name: main,
    repository: { type: 'git', url: 'git+https://github.com/wcpe/mcbot.git' },
    publishConfig,
    mcbot: { revision: manifest.revision },
  };
  const packages = [];
  function add({ alias, file, version, tag }, metadata) {
    const dir = join(root, alias.split('/')[1]);
    mkdirSync(dir);
    const pkg = { ...common, version, ...metadata };
    // 即使手工检查归档，也能看出该平台版本不应更新 latest。
    if (tag !== 'latest') pkg.publishConfig = { ...publishConfig, tag };
    writeFileSync(join(dir, 'package.json'), JSON.stringify(pkg, null, 2) + '\n');
    packages.push({ dir, file });
    return dir;
  }

  const optionalDependencies = {};
  const platforms = {};
  for (const { npmOS, npmCPU, file, size, sha256 } of manifest.assets) {
    const target = `${npmOS}-${npmCPU}`;
    const platform = layout(release, target);
    const dir = add(platform, {
      description: `mcbot CLI 原生程序（${target}）`,
      os: [npmOS], cpu: [npmCPU], files: [file],
      // Windows 文件系统不保留 POSIX 执行位。npm 会给 bin 指向的归档项写入 0755。
      // 平台入口使用独立名称，避免与主包的 mcbot 启动器抢占同一个链接。
      bin: npmOS === 'win32' ? undefined : { [`mcbot-${target}`]: file },
    });
    const dest = join(dir, file);
    copyFileSync(join(dist, file), dest);
    const contents = readFileSync(dest);
    if (contents.length !== size || createHash('sha256').update(contents).digest('hex') !== sha256) {
      throw new Error(`${file} 复制后校验失败`);
    }
    chmodSync(dest, npmOS === 'win32' ? 0o644 : 0o755);
    optionalDependencies[platform.alias] = aliasSpec(platform.version);
    platforms[target] = { file, size, sha256 };
  }
  const launcher = add(layout(release), {
    description: 'mcbot 原生 Minecraft 机器人命令行工具',
    bin: { mcbot: 'cli.cjs' }, files: ['cli.cjs', 'README.md'],
    optionalDependencies, mcbot: { ...common.mcbot, platforms },
  });
  for (const file of ['cli.cjs', 'README.md']) {
    // 保持 Windows 检出与 Linux 的脚本首行、归档内容一致。
    writeFileSync(join(launcher, file), readFileSync(join(here, file), 'utf8').replaceAll('\r\n', '\n'));
  }
  chmodSync(join(launcher, 'cli.cjs'), 0o755);
  return packages;
}

if (existsSync(output)) throw new Error('输出目录已存在，拒绝覆盖');
const manifest = verify();
mkdirSync(dirname(output), { recursive: true });
const tmp = mkdtempSync(join(dirname(output), '.mcbot-npm-'));
try {
  const packages = prepare(tmp, manifest);
  const packed = join(tmp, 'packed');
  mkdirSync(packed);
  execFileSync(process.execPath, [npm, 'pack', '--offline', '--ignore-scripts',
    '--pack-destination', packed, ...packages.map(p => p.dir)], { cwd: tmp, stdio: 'inherit' });
  const files = readdirSync(packed);
  if (files.length !== packages.length || packages.some(p => !files.includes(p.file))) {
    throw new Error('npm pack 未生成预期的完整包集');
  }
  renameSync(packed, output);
} finally {
  rmSync(tmp, { recursive: true, force: true });
}
