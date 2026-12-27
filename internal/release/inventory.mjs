import { createHash } from 'node:crypto';
import { isDeepStrictEqual } from 'node:util';
import { main, source, requireMatch } from '../../npm/publishing.mjs';

export const imageName = 'ghcr.io/wcpe/mcbot';
export const predicates = { source: 'https://slsa.dev/provenance/v1', sbom: 'https://cyclonedx.org/bom' };
export const sha256 = data => createHash('sha256').update(data).digest('hex');

function component(type, ref, name, version, hash) {
  const item = { type, 'bom-ref': ref, name, version };
  if (hash) item.hashes = [{ alg: 'SHA-256', content: hash }];
  return item;
}

// 一个发行集使用同一份物料清单。平台依赖取自 Go 在各程序中实际读到的模块版本。
export function inventory(manifest, files, packages, digest) {
  const { revision, version, assets } = manifest;
  const components = [];
  const dependencies = [];
  const modules = new Set();
  const subjects = new Map(files);
  const link = (ref, dependsOn) => dependencies.push({ ref, dependsOn });
  for (const asset of assets) {
    const name = asset.file;
    requireMatch(files.get(name) === asset.sha256, name + ' 内容与发行清单不符');
    const executable = component('application', name, name, version, asset.sha256);
    components.push(executable);
    const refs = [];
    for (const dep of asset.dependencies) {
      const ref = `pkg:golang/${dep.path}@${dep.version}`;
      if (!modules.has(ref)) {
        modules.add(ref);
        components.push({ ...component('library', ref, dep.path, dep.version), purl: ref });
      }
      refs.push(ref);
    }
    requireMatch(refs.includes('pkg:golang/github.com/wcpe/mcproto@' + manifest.mcprotoVersion),
      name + ' 缺少实际 mcproto 依赖');
    link(name, refs);
  }
  for (const name of ['manifest.json', 'checksums.txt']) {
    components.push(component('file', name, name, version, files.get(name)));
  }
  for (const { file, data, pkg } of packages.values()) {
    const hash = sha256(data);
    subjects.set(file, hash);
    const item = component('application', file, pkg.name.split('/')[1], pkg.version, hash);
    item.group = '@wcpe';
    item.purl = `pkg:npm/${pkg.name.replace('@', '%40')}@${pkg.version}`;
    item.properties = [{ name: 'mcbot:registry', value: pkg.publishConfig.registry }];
    components.push(item);
    link(file, pkg.name === main
      ? Object.keys(pkg.optionalDependencies).map(n => packages.get(n).file)
      : [pkg.files[0]]);
  }
  const imageHash = digest.slice(7);
  components.push(component('container', imageName, imageName, version.slice(1), imageHash));
  link(imageName, assets.filter(a => a.goos === 'linux').map(a => a.file));
  link('mcbot', [imageName, packages.get(main).file, ...files.keys()]);
  const sbom = {
    bomFormat: 'CycloneDX', specVersion: '1.6', version: 1,
    metadata: {
      component: component('application', 'mcbot', 'mcbot', version),
      properties: [
        { name: 'mcbot:repository', value: source }, { name: 'mcbot:revision', value: revision },
        { name: 'mcbot:go', value: manifest.goVersion },
        { name: 'mcbot:mcproto', value: manifest.mcprotoVersion },
      ],
    },
    components, dependencies,
  };
  // 用规范内容生成 UUIDv8，同一次发行在补证明时仍能逐字段对照。
  const h = sha256(JSON.stringify(sbom));
  sbom.serialNumber = `urn:uuid:${h.slice(0, 8)}-${h.slice(8, 12)}-8${h.slice(13, 16)}-a${h.slice(17, 20)}-${h.slice(20, 32)}`;
  return { sbom, revision, files: subjects, image: new Map([[imageName, imageHash]]) };
}

const path = '.github/workflows/release.yml';
const ref = 'refs/heads/main';

// 这里只接受 gh attestation verify 验签成功后的 verificationResult，不能把未验签的声明当作证明。
export function checkProof(results, expected, kind, group) {
  const name = `${group === 'image' ? imageName : 'manifest.json'} ${kind}`;
  const failed = [];
  for (const result of results) {
    const proof = result.verificationResult;
    const cert = proof?.signature?.certificate;
    const statement = proof?.statement;
    if (cert?.sourceRepositoryURI !== source || cert.sourceRepositoryDigest !== expected.revision ||
        cert.sourceRepositoryRef !== ref || cert.subjectAlternativeName !== `${source}/${path}@${ref}` ||
        cert.runnerEnvironment !== 'github-hosted' || cert.buildTrigger !== 'workflow_dispatch' ||
        statement?.predicateType !== predicates[kind]) continue;
    const subjects = statement.subject;
    const invalid = [...expected[group]].filter(([subject, hash]) =>
      !subjects.some(s => s.name === subject && s.digest?.sha256 === hash));
    if (invalid.length || subjects.length !== expected[group].size) {
      failed.push(invalid[0]?.[0] ?? name);
      continue;
    }
    if (kind === 'sbom') {
      if (!isDeepStrictEqual(statement.predicate, expected.sbom)) {
        failed.push('CycloneDX 组件、依赖或摘要');
        continue;
      }
    } else {
      const build = statement.predicate?.buildDefinition;
      const job = build?.externalParameters?.workflow;
      if (job?.repository !== source || job.path !== path || job.ref !== ref ||
          !build.resolvedDependencies?.some(d => d.uri === `git+${source}@${ref}` &&
            d.digest?.gitCommit === expected.revision)) continue;
    }
    return;
  }
  requireMatch(false, `${name} 未找到匹配仓库、工作流和提交的有效证明${failed.length ? '，不符对象 ' + failed[0] : ''}`);
}
