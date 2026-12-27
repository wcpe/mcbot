import assert from 'node:assert/strict';
import test from 'node:test';
import { main, source, githubRegistry } from '../../npm/publishing.mjs';
import { checkProof, imageName, inventory, predicates, sha256 } from './inventory.mjs';

const revision = 'a'.repeat(40);
const ref = 'refs/heads/main';
const path = '.github/workflows/release.yml';
const module = 'github.com/wcpe/mcproto';
const protocol = 'v0.13.0';
const manifest = {
  version: 'v1.2.3', revision, mcprotoVersion: protocol, goVersion: 'go1.26.2',
  assets: ['linux-amd64', 'linux-arm64', 'windows-amd64', 'darwin-amd64', 'darwin-arm64'].map(target => ({
    file: 'mcbot-' + target, goos: target.split('-')[0], sha256: sha256(target),
    dependencies: [{ path: module, version: protocol }, { path: 'example.org/lib', version: 'v1.0.0' }],
  })),
};
const files = new Map(manifest.assets.map(a => [a.file, a.sha256]));
for (const name of ['checksums.txt', 'manifest.json']) files.set(name, sha256(name));
const packages = new Map();
function add(target, extra) {
  const suffix = target ? '-' + target : '';
  const version = '1.2.3' + suffix;
  packages.set(main + suffix, {
    file: 'wcpe-mcbot-' + version + '.tgz', data: Buffer.from(version),
    pkg: { name: main, version, publishConfig: { registry: githubRegistry }, ...extra },
  });
}
const targets = ['linux-x64', 'linux-arm64', 'win32-x64', 'darwin-x64', 'darwin-arm64'];
for (const [i, { file }] of manifest.assets.entries()) add(targets[i], { files: [file] });
add('', { optionalDependencies: Object.fromEntries(targets.map(target =>
  [main + '-' + target, 'npm:' + main + '@1.2.3-' + target])) });
const digest = 'sha256:' + sha256('OCI');
const data = inventory(manifest, files, packages, digest);

// 这些对象仅用于测试验签后的策略，生产入口必须先调用 GitHub CLI 独立验签。
function verified(kind, group) {
  const subject = [...data[group]].map(([name, sha256]) => ({ name, digest: { sha256 } }));
  const predicate = kind === 'sbom' ? structuredClone(data.sbom) : {
    buildDefinition: {
      externalParameters: { workflow: { repository: source, path, ref } },
      resolvedDependencies: [{ uri: 'git+' + source + '@' + ref, digest: { gitCommit: revision } }],
    },
  };
  return { verificationResult: {
    signature: { certificate: {
      sourceRepositoryURI: source, sourceRepositoryDigest: revision, sourceRepositoryRef: ref,
      subjectAlternativeName: `${source}/${path}@${ref}`, runnerEnvironment: 'github-hosted',
      buildTrigger: 'workflow_dispatch',
    } },
    statement: { subject, predicateType: predicates[kind], predicate },
  } };
}

test('物料清单覆盖发行文件、平台包与多架构索引，精确列出每个平台的依赖', () => {
  const bom = data.sbom;
  assert.equal(bom.bomFormat, 'CycloneDX');
  assert.equal(data.files.size, 13);
  assert.equal(data.image.get(imageName), digest.slice(7));
  const components = new Map(bom.components.map(c => [c['bom-ref'], c]));
  assert.equal(components.size, bom.components.length);
  for (const [file, hash] of [...data.files, ...data.image]) {
    assert.deepEqual(components.get(file).hashes, [{ alg: 'SHA-256', content: hash }]);
  }
  const links = new Map(bom.dependencies.map(d => [d.ref, d.dependsOn]));
  for (const name of [imageName, ...manifest.assets.map(a => a.file)]) {
    for (const id of links.get(name)) assert.ok(components.has(id));
  }
  assert.deepEqual(links.get(imageName), ['mcbot-linux-amd64', 'mcbot-linux-arm64']);
  const entry = packages.get(main).file;
  assert.deepEqual(links.get(entry), targets.map(t => 'wcpe-mcbot-1.2.3-' + t + '.tgz'));
  assert.equal(components.get(entry).purl, 'pkg:npm/%40wcpe/mcbot@1.2.3');
  for (const [i, a] of manifest.assets.entries()) {
    const dep = links.get(a.file).map(id => components.get(id)).find(c => c.name === module);
    assert.equal(dep.version, protocol);
    const file = 'wcpe-mcbot-1.2.3-' + targets[i] + '.tgz';
    assert.deepEqual(links.get(file), [a.file]);
    assert.equal(components.get(file).purl, 'pkg:npm/%40wcpe/mcbot@1.2.3-' + targets[i]);
  }
  assert.deepEqual(inventory(manifest, files, packages, digest), data);
  assert.throws(() => inventory({ ...manifest, mcprotoVersion: 'v0.1.0' }, files, packages, digest), /mcproto/);
  const replaced = new Map(files).set('mcbot-linux-arm64', sha256('changed'));
  assert.throws(() => inventory(manifest, replaced, packages, digest), /linux-arm64/);
});

test('文件组和镜像均必须通过来源及物料证明，拒绝缺项、错误仓库、修订和自托管签名', () => {
  for (const group of ['files', 'image']) {
    for (const kind of ['source', 'sbom']) {
      const proof = verified(kind, group);
      checkProof([proof], data, kind, group);
      assert.throws(() => checkProof([], data, kind, group), /未找到/);
      for (const key of ['sourceRepositoryURI', 'sourceRepositoryDigest', 'sourceRepositoryRef',
        'subjectAlternativeName', 'runnerEnvironment', 'buildTrigger']) {
        const wrong = structuredClone(proof);
        wrong.verificationResult.signature.certificate[key] = 'wrong';
        assert.throws(() => checkProof([wrong], data, kind, group), /未找到/);
      }
      const changed = structuredClone(proof);
      const subject = changed.verificationResult.statement.subject.at(-1);
      subject.digest.sha256 = sha256('other');
      assert.throws(() => checkProof([changed], data, kind, group), e => e.message.includes(subject.name));
      checkProof([changed, proof], data, kind, group);
      const altered = proof.verificationResult.statement.predicate;
      if (kind === 'source') altered.buildDefinition.resolvedDependencies[0].digest.gitCommit = 'b'.repeat(40);
      else altered.components.find(c => c.name === module).version = 'v0.1.0';
      assert.throws(() => checkProof([proof], data, kind, group), /未找到/);
    }
  }
});
