// 本地只读注册表直接提供 npm pack 生成的字节，不代理公网，不实现发布接口。
import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import { createHash } from 'node:crypto';
import { once } from 'node:events';
import { readFileSync, readdirSync } from 'node:fs';
import { createServer } from 'node:http';
import { basename, dirname, join } from 'node:path';

function tar(file, entry) {
  // Git Bash 的 GNU tar 可能将 Windows 盘符识别为远程主机。
  const args = entry ? ['-xOzf', basename(file), `package/${entry}`] : ['-tzf', basename(file)];
  return execFileSync('tar', args, { cwd: dirname(file), maxBuffer: 64 << 20 });
}

export function archives(dir, manifest, channel = 'npm') {
  const files = readdirSync(dir);
  assert.equal(files.length, manifest.assets.length + 1);
  const packages = new Map();
  for (const file of files) {
    const path = join(dir, file);
    const pkg = JSON.parse(tar(path, 'package.json'));
    assert.equal(pkg.version, manifest.version.slice(1));
    assert.equal(pkg.mcbot.revision, manifest.revision);
    assert.equal(pkg.repository.url, 'git+https://github.com/wcpe/mcbot.git');
    assert.deepEqual(pkg.publishConfig, channel === 'github'
      ? { registry: 'https://npm.pkg.github.com/' }
      : { registry: 'https://registry.npmjs.org/', access: 'public' });
    assert.equal(pkg.scripts, undefined);
    const entries = tar(path).toString().trim().split(/\r?\n/).sort();
    if (pkg.name === '@wcpe/mcbot') {
      assert.deepEqual(entries, ['package/README.md', 'package/cli.cjs', 'package/package.json']);
      assert.deepEqual(pkg.bin, { mcbot: 'cli.cjs' });
      assert.equal(Object.keys(pkg.optionalDependencies).length, manifest.assets.length);
    } else {
      const asset = manifest.assets.find(a => `@wcpe/mcbot-${a.npmOS}-${a.npmCPU}` === pkg.name);
      assert.ok(asset, pkg.name);
      assert.deepEqual(entries, [`package/${asset.file}`, 'package/package.json']);
      assert.deepEqual(pkg.os, [asset.npmOS]);
      assert.deepEqual(pkg.cpu, [asset.npmCPU]);
      const raw = tar(path, asset.file);
      assert.equal(raw.length, asset.size);
      assert.equal(createHash('sha256').update(raw).digest('hex'), asset.sha256);
    }
    const data = readFileSync(path);
    const integrity = 'sha512-' + createHash('sha512').update(data).digest('base64');
    packages.set(pkg.name, { pkg, file, data, integrity });
  }
  const { pkg } = packages.get('@wcpe/mcbot');
  for (const a of manifest.assets) {
    const target = `${a.npmOS}-${a.npmCPU}`;
    const name = `@wcpe/mcbot-${target}`;
    assert.ok(packages.has(name));
    assert.equal(pkg.optionalDependencies[name], pkg.version);
    assert.deepEqual(pkg.mcbot.platforms[target], { file: a.file, size: a.size, sha256: a.sha256 });
  }
  return packages;
}

export async function registry(t, packages, token) {
  const tarballs = [];
  const requests = [];
  const server = createServer((req, res) => {
    const [name, file] = decodeURIComponent(req.url.slice(1)).split('/-/');
    requests.push(name);
    if (token && req.headers.authorization !== `Bearer ${token}`) {
      res.writeHead(403, { 'content-type': 'application/json' })
        .end(JSON.stringify({ error: '需要 read:packages 权限' }));
      return;
    }
    const entry = packages.get(name);
    if (req.method !== 'GET' || !entry || (file && file !== entry.file)) {
      res.writeHead(404).end();
      return;
    }
    const { data, pkg, integrity } = entry;
    if (file) {
      tarballs.push(name);
      res.writeHead(200, { 'content-type': 'application/octet-stream' }).end(data);
      return;
    }
    const dist = { integrity, tarball: `${url}${name}/-/${entry.file}` };
    res.writeHead(200, { 'content-type': 'application/json' }).end(JSON.stringify({
      name, 'dist-tags': { latest: pkg.version },
      versions: { [pkg.version]: { ...pkg, dist } },
    }));
  });
  server.listen(0, '127.0.0.1');
  await once(server, 'listening');
  t.after(() => server.close());
  const url = `http://127.0.0.1:${server.address().port}/`;
  return { url, tarballs, requests };
}
