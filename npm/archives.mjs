import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import { createHash } from 'node:crypto';
import { lstatSync, readFileSync, readdirSync } from 'node:fs';
import { basename, dirname, join } from 'node:path';
import { aliasSpec, layout, main } from './layout.mjs';
import { ChannelError, githubRegistry, registry, requireMatch } from './publishing.mjs';

function tar(file, entry) {
  // Git Bash 的 GNU tar 可能将 Windows 盘符识别为远程主机。
  const args = entry ? ['-xOzf', basename(file), `package/${entry}`] : ['-tzf', basename(file)];
  return execFileSync('tar', args, {
    cwd: dirname(file), maxBuffer: 64 << 20, stdio: ['ignore', 'pipe', 'pipe'],
  });
}

function checkContents(path, pkg, assets, asset) {
  const entries = tar(path).toString().trim().split(/\r?\n/).sort();
  if (asset) {
    assert.deepEqual(entries, [`package/${asset.file}`, 'package/package.json']);
    assert.equal(pkg.optionalDependencies, undefined);
    assert.deepEqual(pkg.os, [asset.npmOS]);
    assert.deepEqual(pkg.cpu, [asset.npmCPU]);
    assert.deepEqual(pkg.files, [asset.file]);
    assert.deepEqual(pkg.bin, asset.npmOS === 'win32' ? undefined : {
      [`mcbot-${asset.npmOS}-${asset.npmCPU}`]: asset.file,
    });
    const raw = tar(path, asset.file);
    assert.equal(raw.length, asset.size);
    assert.equal(createHash('sha256').update(raw).digest('hex'), asset.sha256);
    return;
  }
  assert.deepEqual(entries, ['package/README.md', 'package/cli.cjs', 'package/package.json']);
  assert.deepEqual(pkg.bin, { mcbot: 'cli.cjs' });
  assert.equal(pkg.os, undefined);
  assert.equal(pkg.cpu, undefined);
  assert.deepEqual(pkg.files, ['cli.cjs', 'README.md']);
  assert.equal(Object.keys(pkg.optionalDependencies).length, assets.length);
  assert.equal(Object.keys(pkg.mcbot.platforms).length, assets.length);
  for (const a of assets) {
    const target = `${a.npmOS}-${a.npmCPU}`;
    const platform = layout(pkg.version, target);
    assert.equal(pkg.optionalDependencies[platform.alias], aliasSpec(platform.version));
    assert.deepEqual(pkg.mcbot.platforms[target], { file: a.file, size: a.size, sha256: a.sha256 });
  }
  for (const entry of ['cli.cjs', 'README.md']) {
    const expected = readFileSync(new URL(entry, import.meta.url), 'utf8').replaceAll('\r\n', '\n');
    assert.ok(tar(path, entry).equals(Buffer.from(expected)));
  }
}

// 按清单枚举受信任的文件名，避免重复、缺失、错源或归档内元数据改变发布顺序。
export function archives(dir, manifest, channel = 'npm') {
  const packages = new Map();
  const files = new Set(readdirSync(dir));
  const release = manifest.version.slice(1);
  for (const asset of [...manifest.assets, null]) {
    const target = asset ? `${asset.npmOS}-${asset.npmCPU}` : '';
    const { alias, version, tag, file } = layout(release, target);
    requireMatch(files.delete(file), `${channel} 缺少或重复归档 ${file}`);
    const path = join(dir, file);
    try {
      assert.ok(lstatSync(path).isFile());
      const pkg = JSON.parse(tar(path, 'package.json'));
      assert.equal(pkg.name, main);
      assert.equal(pkg.version, version);
      assert.equal(pkg.mcbot.revision, manifest.revision);
      assert.equal(pkg.repository.url, 'git+https://github.com/wcpe/mcbot.git');
      const config = channel === 'github' ? { registry: githubRegistry } : { registry, access: 'public' };
      if (asset) config.tag = tag;
      assert.deepEqual(pkg.publishConfig, config);
      for (const key of ['scripts', 'dependencies', 'peerDependencies', 'bundleDependencies', 'bundledDependencies']) {
        assert.equal(pkg[key], undefined);
      }
      checkContents(path, pkg, manifest.assets, asset);
      const data = readFileSync(path);
      const integrity = 'sha512-' + createHash('sha512').update(data).digest('base64');
      packages.set(alias, { alias, tag, pkg, file, data, integrity, path });
    } catch {
      throw new ChannelError(`${channel} 归档 ${file} 的来源、内容或平台与清单不符`);
    }
  }
  requireMatch(!files.size, `${channel} 存在未列入清单的归档`);
  return packages;
}
