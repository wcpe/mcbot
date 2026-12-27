// 本地只读注册表直接提供 npm pack 生成的字节，不代理公网，不实现发布接口。
import { once } from 'node:events';
import { createServer } from 'node:http';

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
