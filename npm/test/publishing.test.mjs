import assert from 'node:assert/strict';
import { createHash } from 'node:crypto';
import { once } from 'node:events';
import { createServer } from 'node:http';
import test from 'node:test';
import { checkLock, oidcEnvironment, readPackage } from '../client.mjs';
import {
  checkAudit, checkIdentity, checkStatement, checkVersion, main, reconcile, registry, source,
} from '../publishing.mjs';

const sha = 'a'.repeat(40);
const version = '1.2.3';
const platforms = ['linux-x64', 'linux-arm64', 'win32-x64', 'darwin-x64', 'darwin-arm64'].map(t => main + '-' + t);
const names = [...platforms, main];
const predicateType = 'https://slsa.dev/provenance/v1';
const packages = new Map(names.map(name => {
  const data = Buffer.from(name);
  const pkg = { name, version, repository: { url: 'git+' + source + '.git' }, mcbot: { revision: sha } };
  return [name, { pkg, data, integrity: 'sha512-' + createHash('sha512').update(data).digest('base64') }];
}));

function metadata(name) {
  const { pkg, integrity } = packages.get(name);
  return { ...structuredClone(pkg), dist: {
    integrity, tarball: registry + name + '/-/archive.tgz',
    attestations: { provenance: { predicateType } },
  } };
}

// 注册表和下载后的验签分开记录，写入成功不代表包已可见或已有证明。
function fixture() {
  const remote = new Map();
  const actions = [];
  const client = {
    read: async name => ({ name, versions: remote.has(name) ? { [version]: remote.get(name) } : {} }),
    validate: checkVersion,
    async publish({ pkg }) {
      assert.ok(!remote.has(pkg.name), '禁止覆盖同版');
      actions.push(pkg.name);
      remote.set(pkg.name, metadata(pkg.name));
    },
    async verify(entries) {
      actions.push(entries.map(e => e.pkg.name));
      for (const e of entries) checkVersion(e, remote.get(e.pkg.name));
    },
    wait: async () => {},
  };
  return { remote, actions, client };
}

test('预演不写入，五个平台全部下载核对后才发布主包，重复执行不重发', async () => {
  const { client, actions, remote } = fixture();
  await reconcile(packages, 'preview', client);
  assert.equal(remote.size, 0);
  await reconcile(packages, 'publish', client);
  assert.deepEqual(actions, [...platforms, platforms, main, [main]]);
  actions.length = 0;
  await reconcile(packages, 'publish', client);
  await reconcile(packages, 'verify', client);
  assert.deepEqual(actions, [names, names]);
});

test('平台写入后断线，恢复重新验签并只补缺包', async () => {
  const { actions, client, remote } = fixture();
  const publish = client.publish;
  client.publish = async entry => {
    await publish(entry);
    if (entry.pkg.name === platforms[1]) throw new Error('中断');
  };
  await assert.rejects(reconcile(packages, 'publish', client), /中断/);
  assert.deepEqual([...remote.keys()], platforms.slice(0, 2));
  client.publish = publish;
  actions.length = 0;
  await reconcile(packages, 'publish', client);
  assert.deepEqual(actions, [platforms.slice(0, 2), ...platforms.slice(2), platforms, main, [main]]);
});

test('身份拒绝、版本冲突、证明缺失、主包已经悬空都停止', async () => {
  for (const mutate of [
    e => { e.version = '1.2.4'; },
    e => { e.repository.url += '/other'; },
    e => { e.mcbot.revision = '0'.repeat(40); },
    e => { e.dist.integrity += 'x'; },
    e => { e.dist.tarball = 'https://example.invalid/wrong'; },
    e => { delete e.dist.attestations; },
  ]) {
    const { client, actions, remote } = fixture();
    const name = platforms.at(-1);
    const other = metadata(name);
    mutate(other);
    remote.set(name, other);
    await assert.rejects(reconcile(packages, 'publish', client), /冲突|provenance/);
    assert.deepEqual(actions, []);
  }
  const { client, actions, remote } = fixture();
  remote.set(main, metadata(main));
  await assert.rejects(reconcile(packages, 'publish', client), /不完整/);
  remote.clear();
  client.read = () => null;
  await assert.rejects(reconcile(packages, 'publish', client), /首次建包/);
  client.read = () => ({ versions: {}, repository: { url: source + '-fork' } });
  await assert.rejects(reconcile(packages, 'publish', client), /其他仓库/);
  client.read = () => ({ versions: {} });
  client.publish = () => { throw new Error('身份拒绝'); };
  await assert.rejects(reconcile(packages, 'publish', client), /身份拒绝/);
  assert.deepEqual(actions, []);
});

test('预检最后一个包时也能阻止回退 latest，允许同一核心版本由候选版转正式版', async () => {
  for (const latest of ['10.0.0', '1.10.0', '1.2.4-rc.1', '1.2.4+build.2', '1.2.4-rc.1+build.2', 'unknown']) {
    const { actions, client } = fixture();
    const read = client.read;
    client.read = name => name === main ? { versions: {}, 'dist-tags': { latest } } : read(name);
    await assert.rejects(reconcile(packages, 'publish', client), /mcbot .*latest/);
    assert.deepEqual(actions, []);
  }
  for (const latest of ['1.2.3-rc.1', '1.2.2+build.2', '1.1.99', '0.99.99']) {
    const { actions, client } = fixture();
    const read = client.read;
    client.read = async name => ({ ...await read(name), 'dist-tags': { latest } });
    await reconcile(packages, 'publish', client);
    assert.deepEqual(actions, [...platforms, platforms, main, [main]]);
  }
});

test('传播等待有界，只重读不重写，缺包或验签错误不能发布主包', async () => {
  const { client, actions } = fixture();
  client.read = () => ({ versions: {} });
  const waits = [];
  client.wait = i => waits.push(i);
  await assert.rejects(reconcile(packages, 'publish', client), /尚不可见/);
  assert.deepEqual(actions, [platforms[0]]);
  assert.deepEqual(waits, [1, 2, 3, 4, 5]);
  const second = fixture();
  second.client.verify = () => { throw new Error('来源无效'); };
  await assert.rejects(reconcile(packages, 'publish', second.client), /来源无效/);
  assert.deepEqual(second.actions, platforms);
  await assert.rejects(reconcile(packages, 'verify', second.client), /尚未发布/);
});

test('仅 GitHub 托管的指定工作流可申请 OIDC，不继承开发机配置或提供凭据回退', () => {
  const env = {
    GITHUB_EVENT_NAME: 'workflow_dispatch', GITHUB_ACTIONS: 'true', GITHUB_REPOSITORY: 'wcpe/mcbot',
    GITHUB_SHA: sha, GITHUB_REF: 'refs/heads/main', GITHUB_SERVER_URL: 'https://github.com',
    GITHUB_WORKFLOW_REF: 'wcpe/mcbot/.github/workflows/release.yml@refs/heads/main',
    RUNNER_ENVIRONMENT: 'github-hosted', ACTIONS_ID_TOKEN_REQUEST_TOKEN: 'fixture',
    ACTIONS_ID_TOKEN_REQUEST_URL: 'https://example.invalid',
  };
  checkIdentity(env, sha);
  for (const key of Object.keys(env)) assert.throws(() => checkIdentity({ ...env, [key]: '' }, sha));
  for (const key of ['NPM_TOKEN', 'NODE_AUTH_TOKEN', 'NPM_ID_TOKEN']) {
    assert.throws(() => checkIdentity({ ...env, [key]: 'fixture' }, sha));
  }
  assert.throws(() => checkIdentity(env, 'b'.repeat(40)));
  assert.throws(() => checkIdentity({ ...env, GITHUB_EVENT_NAME: 'pull_request' }, sha));
  const allowed = oidcEnvironment({ ...env, GH_TOKEN: 'fixture', npm_config_userconfig: 'fixture' });
  assert.ok(!('GH_TOKEN' in allowed) && !('npm_config_userconfig' in allowed));
});

test('验签后还需核对签名身份、工作流、仓库、修订和归档摘要', () => {
  const entry = packages.get(main);
  const ref = 'refs/heads/main';
  const path = '.github/workflows/release.yml';
  const id = source + '/actions/runs/123/attempts/1';
  const signer = `URI:${source}/${path}@${ref}`;
  const statement = {
    predicateType,
    subject: [{ name: 'pkg:npm/%40wcpe/mcbot@1.2.3', digest: {
      sha512: createHash('sha512').update(entry.data).digest('hex'),
    } }],
    predicate: {
      buildDefinition: {
        externalParameters: { workflow: { path, repository: source, ref } },
        internalParameters: { github: { event_name: 'workflow_dispatch' } },
        resolvedDependencies: [{ uri: 'git+' + source + '@' + ref, digest: { gitCommit: sha } }],
      },
      runDetails: { builder: { id: 'https://github.com/actions/runner/github-hosted' }, metadata: { invocationId: id } },
    },
  };
  assert.equal(checkStatement(entry, statement, signer), id);
  assert.throws(() => checkStatement(entry, statement, signer + '/other'));
  for (const mutate of [
    s => { s.predicate.buildDefinition.externalParameters.workflow.repository += '-fork'; },
    s => { s.predicate.buildDefinition.externalParameters.workflow.path = 'ci.yml'; },
    s => { s.predicate.buildDefinition.resolvedDependencies[0].digest.gitCommit = 'b'.repeat(40); },
    s => { s.subject[0].digest.sha512 = '0'.repeat(128); },
  ]) {
    const changed = structuredClone(statement);
    mutate(changed);
    assert.throws(() => checkStatement(entry, changed, signer), /来源证明/);
  }
  assert.throws(() => checkAudit([entry], { invalid: [], missing: [], verified: [] }), /缺少/);
  assert.throws(() => checkLock({ ['node_modules/' + main]: { version, integrity: entry.integrity,
    resolved: 'https://example.invalid/mcbot' } }, [entry], registry), /目标源/);
});

test('注册表拒绝读取时不当成未发布，不输出响应体或请求头', async t => {
  const server = createServer((req, res) => {
    res.writeHead(403).end('private response');
  });
  server.listen(0, '127.0.0.1');
  await once(server, 'listening');
  t.after(() => server.close());
  await assert.rejects(readPackage(`http://127.0.0.1:${server.address().port}/`, main,
    { Authorization: 'Bearer fixture' }), error =>
    /HTTP 403/.test(error.message) && !/fixture|private response/.test(error.message));
});

test('GitHub Packages 仅接受仓库身份，检查本源元数据，不依赖公共 npm 证明', async t => {
  const { githubClient } = await import('../client.mjs');
  const { githubRegistry } = await import('../publishing.mjs');
  assert.throws(() => githubClient('preview', sha, ''), /仓库身份/);
  const marker = 'isolated-reader';
  let lookups = 0;
  const remote = new Map(names.map(name => {
    const pkg = metadata(name);
    pkg.dist.tarball = githubRegistry + 'download/' + name;
    delete pkg.dist.attestations;
    return [name, pkg];
  }));
  t.mock.method(globalThis, 'fetch', async (address, options) => {
    lookups++;
    assert.equal(options.headers.Authorization, 'Bearer ' + marker);
    assert.equal(options.redirect, 'error');
    assert.equal(new URL(address).origin + '/', githubRegistry);
    const name = decodeURIComponent(new URL(address).pathname.slice(1));
    if (!remote.has(name)) return new Response(null, { status: 404 });
    return Response.json({ name, versions: { [version]: remote.get(name) } });
  });
  const client = githubClient('preview', sha, marker);
  await reconcile(packages, 'preview', client);
  assert.equal(lookups, names.length * 2);
  remote.get(main).dist.tarball = registry + 'wrong';
  await assert.rejects(reconcile(packages, 'preview', client), /冲突/);
  remote.clear();
  await reconcile(packages, 'preview', client);
  await assert.rejects(reconcile(packages, 'verify', client), /尚未发布/);
});
