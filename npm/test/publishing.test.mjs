import assert from 'node:assert/strict';
import { createHash } from 'node:crypto';
import { once } from 'node:events';
import { createServer } from 'node:http';
import test from 'node:test';
import { checkLock, oidcEnvironment, publishArgs, readPackage } from '../client.mjs';
import {
  RegistryPending, checkAudit, checkIdentity, checkStatement, checkVersion, checkWorkflow, githubRegistry, main,
  npmVisibilityMs, reconcile, registry, source, waitForRegistry,
} from '../publishing.mjs';

const sha = 'a'.repeat(40);
const version = '1.2.3';
const platforms = ['linux-x64', 'linux-arm64', 'win32-x64', 'darwin-x64', 'darwin-arm64'].map(t => main + '-' + t);
const names = [...platforms, main];
const predicateType = 'https://slsa.dev/provenance/v1';
const packages = new Map(names.map(alias => {
  const data = Buffer.from(alias);
  const suffix = alias.slice(main.length);
  const tag = suffix ? 'platform' + suffix : 'latest';
  const pkg = {
    name: main, version: version + suffix, repository: { url: 'git+' + source + '.git' }, mcbot: { revision: sha },
  };
  if (suffix) {
    const [, os, cpu] = suffix.split('-');
    pkg.os = [os];
    pkg.cpu = [cpu];
  } else {
    pkg.optionalDependencies = Object.fromEntries(platforms.map(key =>
      [key, 'npm:' + main + '@' + version + key.slice(main.length)]));
  }
  return [alias, { alias, tag, pkg, data, integrity: 'sha512-' + createHash('sha512').update(data).digest('base64') }];
}));

function metadata(name) {
  const { pkg, integrity } = packages.get(name);
  return { ...structuredClone(pkg), dist: {
    integrity, tarball: registry + main + '/-/mcbot-' + pkg.version + '.tgz',
    attestations: { provenance: { predicateType } },
  } };
}

// 注册表和下载后的验签分开记录，写入成功不代表包已可见或已有证明。
function fixture() {
  const remote = new Map();
  const actions = [];
  const tags = {};
  const waits = [];
  let elapsed = 0;
  const client = {
    read: async name => {
      assert.equal(name, main);
      const versions = Object.fromEntries([...remote].map(([key, data]) => [packages.get(key).pkg.version, data]));
      return { name, versions, 'dist-tags': { ...tags } };
    },
    validate: checkVersion,
    async publish({ alias, tag, pkg }) {
      assert.ok(!remote.has(alias), '禁止覆盖同版');
      assert.equal(pkg.name, main);
      assert.equal(tag, alias === main ? 'latest' : 'platform-' + alias.slice(main.length + 1));
      actions.push(alias);
      remote.set(alias, metadata(alias));
      tags[tag] = pkg.version;
    },
    async verify(entries) {
      actions.push(entries.map(e => e.alias));
      for (const e of entries) checkVersion(e, remote.get(e.alias));
    },
    now: () => elapsed,
    wait: async ms => { waits.push(ms); elapsed += ms; },
  };
  return { remote, actions, tags, client, waits };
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
    if (entry.alias === platforms[1]) throw new Error('中断');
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
    e => { e.name = platforms.at(-1); },
    e => { e.cpu = ['other']; },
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

test('按入口正式版本阻止回退 latest，允许同一核心版本由候选版转正式版', async () => {
  for (const latest of ['10.0.0', '1.10.0', '1.2.4-rc.1', '1.2.4+build.2', '1.2.4-rc.1+build.2', 'unknown']) {
    const { actions, client, tags } = fixture();
    tags.latest = latest;
    await assert.rejects(reconcile(packages, 'publish', client), /mcbot .*latest/);
    assert.deepEqual(actions, []);
  }
  for (const latest of ['1.2.3-rc.1', '1.2.2+build.2', '1.1.99', '0.99.99']) {
    const { actions, client, tags } = fixture();
    tags.latest = latest;
    await reconcile(packages, 'publish', client);
    assert.deepEqual(actions, [...platforms, platforms, main, [main]]);
  }
});

test('传播等待有界，只重读不重写，缺包或验签错误不能发布主包', async () => {
  const { client, actions, waits } = fixture();
  client.read = () => ({ versions: {} });
  await assert.rejects(reconcile(packages, 'publish', client), /尚不可见/);
  assert.deepEqual(actions, [platforms[0]]);
  assert.deepEqual(waits.slice(0, 5), [2000, 4000, 8000, 16000, 30000]);
  assert.equal(Math.max(...waits), 30000);
  assert.equal(client.now(), npmVisibilityMs);
  const second = fixture();
  second.client.verify = () => { throw new Error('来源无效'); };
  await assert.rejects(reconcile(packages, 'publish', second.client), /来源无效/);
  assert.deepEqual(second.actions, platforms);
  await assert.rejects(reconcile(packages, 'verify', second.client), /尚未发布/);
});

test('六个版本分批传播，版本表和标签有先后，每个版本仅写入一次', async () => {
  const { client, actions, tags } = fixture();
  tags.latest = '1.2.2';
  const { read, publish } = client;
  let pending;
  client.publish = async entry => {
    await publish(entry);
    pending = { entry, start: client.now() };
  };
  client.read = async name => {
    const record = await read(name);
    if (!pending) return record;
    const { entry, start } = pending;
    const ms = client.now() - start;
    if (ms < 2000) throw new RegistryPending('暂时限流');
    if (ms < 6000) return null;
    if (ms < 14 * 60_000) delete record.versions[entry.pkg.version];
    if (ms < 14 * 60_000 && entry.alias === main) record['dist-tags'].latest = '1.2.2';
    else if (ms < 15 * 60_000) delete record['dist-tags'][entry.tag];
    return record;
  };
  await reconcile(packages, 'publish', client);
  assert.equal(client.now(), 6 * 15 * 60_000);
  assert.deepEqual(actions, [...platforms, platforms, main, [main]]);
});

test('等待入口标签期间，第三个版本占用 latest 立即停止', async () => {
  const { client, actions, tags, waits } = fixture();
  tags.latest = '1.2.2';
  const publish = client.publish;
  client.publish = async entry => {
    await publish(entry);
    if (entry.alias === main) tags.latest = '1.2.4';
  };
  await assert.rejects(reconcile(packages, 'publish', client), /latest 变化/);
  assert.deepEqual(actions, [...platforms, platforms, main]);
  assert.deepEqual(waits, []);
});

test('读请求耗时计入预算，超时后不重发，摘要冲突立即停止', async () => {
  const { client, waits } = fixture();
  let reads = 0;
  await assert.rejects(waitForRegistry(client, async () => {
    reads++;
    await client.wait(9000);
    throw new RegistryPending('尚未同步');
  }, 10000), /尚未同步/);
  assert.equal(reads, 1);
  assert.deepEqual(waits, [9000, 1000]);

  const other = fixture();
  const read = other.client.read;
  other.client.read = async name => {
    const result = await read(name);
    if (other.actions.length) {
      const entry = Object.values(result.versions)[0];
      entry.dist.integrity += 'x';
      result['dist-tags'] = {};
    }
    return result;
  };
  await assert.rejects(reconcile(packages, 'publish', other.client), /冲突/);
  assert.deepEqual(other.actions, [platforms[0]]);
  assert.deepEqual(other.waits, []);
});

test('写请求结果不明时立即停止，不进入传播重试', async () => {
  const { client, actions, waits } = fixture();
  const publish = client.publish;
  client.publish = async entry => {
    await publish(entry);
    throw new RegistryPending('写入后连接中断');
  };
  await assert.rejects(reconcile(packages, 'publish', client), /写入后连接中断/);
  assert.deepEqual(actions, [platforms[0]]);
  assert.deepEqual(waits, []);
});

test('独立验收允许归档延迟，重试全程不写入', async () => {
  const { client, actions, waits } = fixture();
  await reconcile(packages, 'publish', client);
  actions.length = 0;
  const verify = client.verify;
  client.verify = async entries => {
    if (!waits.length) throw new RegistryPending('归档暂未同步');
    return verify(entries);
  };
  client.publish = () => assert.fail('验收禁止写入');
  await reconcile(packages, 'verify', client);
  assert.deepEqual(actions, [names]);
  assert.deepEqual(waits, [2000]);
});

test('只恢复公共 npm 临时读错误，权限错误和其他注册表不重试', async t => {
  let status = 503;
  t.mock.method(globalThis, 'fetch', async () => new Response(null, { status }));
  await assert.rejects(readPackage(registry, main), RegistryPending);
  await assert.rejects(readPackage(githubRegistry, main), e => !(e instanceof RegistryPending) && /503/.test(e.message));
  status = 403;
  await assert.rejects(readPackage(registry, main), e => !(e instanceof RegistryPending) && /403/.test(e.message));
});

test('公共 npm 接收响应头或读取正文期间超时，均按临时读取失败处理', async t => {
  const timeout = () => { throw new DOMException('读取超时', 'TimeoutError'); };
  const fetch = t.mock.method(globalThis, 'fetch', timeout);
  await assert.rejects(readPackage(registry, main), RegistryPending);
  fetch.mock.mockImplementation(async () => ({ ok: true, status: 200, json: timeout }));
  await assert.rejects(readPackage(registry, main), RegistryPending);
});

test('仅给平台发布命令指定标签，两个注册表均保留入口的默认防回退检查', () => {
  for (const url of [registry, githubRegistry]) {
    for (const entry of packages.values()) {
      const spec = { ...entry, path: 'candidate.tgz' };
      const args = publishArgs(spec, url);
      assert.deepEqual(args.slice(0, 2), ['publish', spec.path]);
      assert.ok(args.includes('--ignore-scripts') && args.includes('--registry=' + url));
      assert.equal(args.includes('--provenance'), url === registry);
      assert.equal(args.includes('--access=public'), url === registry);
      assert.deepEqual(args.filter(x => x.startsWith('--tag')), entry.alias === main
        ? [] : ['--tag=platform-' + entry.pkg.version.slice(version.length + 1)]);
    }
  }
});

test('归档迟于版本表可见时只重试下载，平台验签完成后只发布一次入口', async () => {
  const { actions, client, waits } = fixture();
  const verify = client.verify;
  let pending = true;
  client.verify = async entries => {
    if (pending) {
      pending = false;
      throw new RegistryPending('暂未同步');
    }
    return verify(entries);
  };
  await reconcile(packages, 'publish', client);
  assert.deepEqual(waits, [2000]);
  assert.deepEqual(actions, [...platforms, platforms, main, [main]]);
  const timeout = fixture();
  timeout.client.verify = () => { throw new RegistryPending('暂未同步'); };
  await assert.rejects(reconcile(packages, 'publish', timeout.client), /暂未同步/);
  assert.equal(timeout.client.now(), 4 * 60_000);
  assert.deepEqual(timeout.actions, platforms);
});

test('较新的平台版本已上传时，旧版任务不能倒退对应的发布标签', async () => {
  const other = fixture();
  other.tags['platform-win32-x64'] = '1.2.4-win32-x64';
  await assert.rejects(reconcile(packages, 'publish', other.client), /回退 platform-win32-x64/);
  assert.deepEqual(other.actions, []);
});

test('恢复、验收和发布入口前均拒绝已上传版本的标签缺失或指向其他版本', async () => {
  const { alias, tag } = packages.get(platforms[0]);
  for (const value of [undefined, '1.2.2-linux-x64', '1.2.4-linux-x64']) {
    const partial = fixture();
    partial.remote.set(alias, metadata(alias));
    partial.tags[tag] = value;
    await assert.rejects(reconcile(packages, 'publish', partial.client), /platform-linux-x64/);
    assert.deepEqual(partial.actions, []);

    const complete = fixture();
    await reconcile(packages, 'publish', complete.client);
    complete.tags[tag] = value;
    complete.actions.length = 0;
    await assert.rejects(reconcile(packages, 'verify', complete.client), /platform-linux-x64/);
    assert.deepEqual(complete.actions, []);
  }
});

test('平台版本不能抢占 latest，入口发布前必须重新核对版本表', async () => {
  const first = fixture();
  first.tags.latest = '1.2.2';
  const publish = first.client.publish;
  first.client.publish = async entry => {
    await publish(entry);
    first.tags.latest = entry.pkg.version;
  };
  await assert.rejects(reconcile(packages, 'publish', first.client), /latest 变化/);
  assert.deepEqual(first.actions, [platforms[0]]);

  for (const change of [
    state => { state.tags.latest = '1.2.4'; },
    state => { state.remote.set(main, metadata(main)); },
    state => { state.remote.delete(platforms[0]); },
    state => { state.tags['platform-linux-x64'] = '1.2.4-linux-x64'; },
  ]) {
    const state = fixture();
    state.client.verify = async () => change(state);
    await assert.rejects(reconcile(packages, 'publish', state.client), /变化|冲突/);
    assert.deepEqual(state.actions, platforms);
  }
  const done = fixture();
  await reconcile(packages, 'publish', done.client);
  done.tags.latest = '1.2.2';
  await assert.rejects(reconcile(packages, 'verify', done.client), /latest 不符/);
});

test('错误别名、标签及混入旧独立包名都不能发布', async () => {
  for (const change of [
    entries => { entries.get(platforms[0]).tag = 'latest'; },
    entries => { entries.get(platforms[1]).pkg.name = platforms[1]; },
    entries => { entries.get(platforms[2]).pkg.version = version; },
    entries => { entries.get(main).pkg.optionalDependencies[platforms[0]] = version; },
  ]) {
    const { client, actions } = fixture();
    const entries = structuredClone(packages);
    change(entries);
    await assert.rejects(reconcile(entries, 'publish', client), /不匹配/);
    assert.deepEqual(actions, []);
  }
});

test('同名多版本锁记录按别名分开，拒绝独立包名及平台错配', () => {
  const entries = [...packages.values()];
  const lock = Object.fromEntries(entries.map(({ alias, pkg, integrity }) => [
    'node_modules/' + alias, { name: main, version: pkg.version, integrity, resolved: registry + 'archive.tgz' },
  ]));
  checkLock(lock, entries, registry);
  for (const change of [{ name: platforms[0] }, { name: undefined }, { version }, { integrity: 'other' }]) {
    const altered = structuredClone(lock);
    Object.assign(altered['node_modules/' + platforms[0]], change);
    assert.throws(() => checkLock(altered, entries, registry), /目标源/);
  }
});

test('同名不同版本的签名必须唯一，并与该版本实际安装的别名相符', () => {
  const entry = packages.get(platforms[0]);
  const proof = {
    name: main, version: entry.pkg.version, registry, location: 'node_modules/' + entry.alias,
    attestationBundles: [{ predicateType, bundle: { verificationMaterial: {} } }],
  };
  const audit = verified => checkAudit([entry], { invalid: [], missing: [], verified });
  for (const invalid of [
    [proof, proof], [{ ...proof, location: 'node_modules/' + main }],
    [{ ...proof, version }], [{ ...proof, name: entry.alias }], [{ ...proof, registry: githubRegistry }],
  ]) assert.throws(() => audit(invalid), /缺少唯一/);
  // 不同版本不应被当成重复记录。匹配成功后仍需检查实际证书和声明。
  assert.throws(() => audit([proof, { ...proof, version }]), /缺少签名证书/);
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
  checkWorkflow(env, sha, 'resume', 'github');
  assert.throws(() => checkWorkflow({ ...env, GITHUB_SHA: 'b'.repeat(40) }, sha));
  checkWorkflow({ ...env, GITHUB_SHA: 'b'.repeat(40) }, sha, 'resume', 'github');
  checkWorkflow({ ...env, GITHUB_SHA: 'b'.repeat(40), MCBOT_RELEASE_MODE: 'resume' }, sha, 'publish', 'github');
  assert.throws(() => checkWorkflow({ ...env, GITHUB_SHA: 'b'.repeat(40) }, sha, 'resume', 'npm'));
  assert.throws(() => checkWorkflow({ ...env, GITHUB_SHA: 'b'.repeat(40), MCBOT_RELEASE_MODE: 'resume' }, sha, 'publish', 'npm'));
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
  assert.throws(() => githubClient('preview', sha, ''), /仓库身份/);
  const marker = 'isolated-reader';
  let lookups = 0;
  const remote = new Map(names.map(name => {
    const pkg = metadata(name);
    pkg.dist.tarball = githubRegistry + 'download/' + main + '/' + pkg.version;
    delete pkg.dist.attestations;
    return [name, pkg];
  }));
  t.mock.method(globalThis, 'fetch', async (address, options) => {
    lookups++;
    assert.equal(options.headers.Authorization, 'Bearer ' + marker);
    assert.equal(options.redirect, 'error');
    assert.equal(new URL(address).origin + '/', githubRegistry);
    const name = decodeURIComponent(new URL(address).pathname.slice(1));
    assert.equal(name, main);
    if (!remote.size) return new Response(null, { status: 404 });
    return Response.json({
      name, versions: Object.fromEntries([...remote.values()].map(pkg => [pkg.version, pkg])),
      'dist-tags': Object.fromEntries([...packages.values()].map(e => [e.tag, e.pkg.version])),
    });
  });
  const client = githubClient('preview', sha, marker);
  await reconcile(packages, 'preview', client);
  assert.equal(lookups, 2);
  for (const pkg of remote.values()) delete pkg.mcbot;
  await reconcile(packages, 'preview', client);
  remote.get(main).dist.tarball = registry + 'wrong';
  await assert.rejects(reconcile(packages, 'preview', client), /冲突/);
  remote.clear();
  await reconcile(packages, 'preview', client);
  await assert.rejects(reconcile(packages, 'verify', client), /尚未发布/);
});
