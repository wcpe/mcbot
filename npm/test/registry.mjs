// 只提供真实包名的一份版本表。别名若被当成独立包请求，测试必须失败。
import { once } from 'node:events';
import { createServer } from 'node:http';
import { main } from '../layout.mjs';

export async function registry(t, packages, token) {
  const tarballs = [];
  const requests = [];
  const files = new Map([...packages.values()].map(e => [e.file, e]));
  const server = createServer((req, res) => {
    const [name, file] = decodeURIComponent(req.url.slice(1)).split('/-/');
    requests.push(name);
    if (token && req.headers.authorization !== `Bearer ${token}`) {
      res.writeHead(403, { 'content-type': 'application/json' })
        .end(JSON.stringify({ error: '需要 read:packages 权限' }));
      return;
    }
    if (req.method !== 'GET' || name !== main || (file && !files.has(file))) {
      res.writeHead(404).end();
      return;
    }
    if (file) {
      const { pkg, data } = files.get(file);
      tarballs.push(pkg.version);
      res.writeHead(200, { 'content-type': 'application/octet-stream' }).end(data);
      return;
    }
    const versions = {};
    const tags = {};
    for (const entry of files.values()) {
      const { tag, pkg, integrity } = entry;
      const dist = { integrity, tarball: `${url}${name}/-/${entry.file}` };
      versions[pkg.version] = { ...pkg, dist };
      tags[tag] = pkg.version;
    }
    res.writeHead(200, { 'content-type': 'application/json' }).end(JSON.stringify({
      name, 'dist-tags': tags, versions,
    }));
  });
  server.listen(0, '127.0.0.1');
  await once(server, 'listening');
  t.after(() => server.close());
  const url = `http://127.0.0.1:${server.address().port}/`;
  return { url, tarballs, requests };
}
