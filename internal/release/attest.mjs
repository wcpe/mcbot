// 签发与检查必须使用同一批已按 ID 下载的文件。此工具只读远端，签发交给正式工作流。
import { execFileSync } from 'node:child_process';
import { appendFileSync, lstatSync, mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { setTimeout } from 'node:timers/promises';
import { archives } from '../../npm/archives.mjs';
import { ChannelError, checkWorkflow, requireMatch } from '../../npm/publishing.mjs';
import { checkProof, imageName, inventory, predicates, sha256 } from './inventory.mjs';

const { VERSION, REVISION, IMAGE_DIGEST, MANIFEST_SHA256, GH_TOKEN, GITHUB_OUTPUT } = process.env;
const dir = '.tmp/proofs';
const manifestPath = 'dist/manifest.json';
const indexPath = join(dir, 'index.json');

function read(path) {
  try {
    if (lstatSync(path).isFile()) return readFileSync(path);
  } catch {
    // 统一报告相对文件名，不回显系统路径。
  }
  throw new ChannelError(path + ' 缺失或无法作为普通文件读取');
}

function prepare() {
  const raw = read(manifestPath);
  requireMatch(sha256(raw) === MANIFEST_SHA256, 'manifest.json 发行清单摘要不符');
  const manifest = JSON.parse(raw);
  requireMatch(manifest.version === VERSION && manifest.revision === REVISION &&
    manifest.assets.length === 5 && /^v\d+\.\d+\.\d+$/.test(VERSION) && /^[a-f0-9]{40}$/.test(REVISION),
  '发行清单、版本或提交与已验证的产物不符');
  const files = new Map();
  for (const { file, sha256: hash } of manifest.assets) {
    const actual = sha256(read(join('dist', file)));
    requireMatch(hash === actual, file + ' 与发行清单不符');
    files.set(file, actual);
  }
  files.set('manifest.json', sha256(raw));
  const sums = read('dist/checksums.txt');
  requireMatch(sums.toString() === [...files].map(([f, h]) => `${h}  ${f}\n`).join(''), 'checksums.txt 与发行文件不符');
  files.set('checksums.txt', sha256(sums));
  const packages = archives('.tmp/packages/github', manifest, 'github');
  const image = JSON.parse(read('.tmp/image/image.json'));
  const archive = '.tmp/image/image.tar';
  requireMatch(image.tag === `${imageName}:${VERSION.slice(1)}` && image.revision === REVISION &&
    image.digest === IMAGE_DIGEST && /^sha256:[0-9a-f]{64}$/.test(IMAGE_DIGEST) &&
    image.archiveSHA256 === sha256(read(archive)), 'OCI 版本、索引或归档摘要不符');
  const extract = name => execFileSync('tar', ['-xOf', archive, name], { maxBuffer: 1 << 20 });
  const root = JSON.parse(extract('index.json'));
  const index = extract('blobs/sha256/' + IMAGE_DIGEST.slice(7));
  const targets = JSON.parse(index).manifests.map(m => m.platform.os + '/' + m.platform.architecture).sort();
  requireMatch(root.manifests.length === 1 && root.manifests[0].digest === IMAGE_DIGEST &&
    'sha256:' + sha256(index) === IMAGE_DIGEST && targets.join() === 'linux/amd64,linux/arm64',
  'OCI 索引内容或平台不符');

  const expected = inventory(manifest, files, packages, IMAGE_DIGEST);
  mkdirSync(dir, { recursive: true });
  writeFileSync(indexPath, index);
  writeFileSync(join(dir, 'subjects.txt'), [...expected.files].map(([f, h]) => `${h}  ${f}\n`).join(''));
  writeFileSync(join(dir, 'sbom.json'), JSON.stringify(expected.sbom, null, 2) + '\n');
  console.log(`- ${VERSION} ${REVISION}，mcproto ${manifest.mcprotoVersion}，清单 ${MANIFEST_SHA256}`);
  console.log(`- ${expected.files.size} 份归档与发行文件，镜像 ${imageName}@${IMAGE_DIGEST}`);
  return expected;
}

async function exists(hash, predicate) {
  const url = new URL('https://api.github.com/repos/wcpe/mcbot/attestations/sha256:' + hash);
  url.searchParams.set('predicate_type', predicate);
  url.searchParams.set('per_page', '1');
  const response = await fetch(url, {
    headers: { Authorization: `Bearer ${GH_TOKEN}`, 'X-GitHub-Api-Version': '2026-03-10' },
    redirect: 'error', signal: AbortSignal.timeout(30000),
  });
  if (response.status === 404) return false;
  requireMatch(response.ok, `读取 ${hash} 证明失败 HTTP ${response.status}`);
  const results = (await response.json()).attestations;
  requireMatch(Array.isArray(results), '无法确认既有证明');
  return results.length > 0;
}

async function verify(expected, kind, group, retry) {
  // OCI 索引原文的 SHA-256 就是不可变镜像摘要，不需要在签名任务中登录注册表。
  const file = group === 'files' ? manifestPath : indexPath;
  const object = group === 'files' ? 'manifest.json' : imageName;
  const args = ['attestation', 'verify', file, '--repo', 'wcpe/mcbot', '--format', 'json',
    '--signer-workflow', 'wcpe/mcbot/.github/workflows/release.yml', '--deny-self-hosted-runners',
    '--source-ref', 'refs/heads/main', '--source-digest', REVISION, '--predicate-type', predicates[kind]];
  for (let attempt = 0; ; attempt++) {
    let results;
    try {
      results = JSON.parse(execFileSync('gh', args, {
        timeout: 90000, maxBuffer: 16 << 20, stdio: ['ignore', 'pipe', 'pipe'],
      }));
    } catch {
      if (!retry || attempt >= 3) throw new ChannelError(`${object} 缺少 ${kind} 证明或 GitHub 验签失败`);
      await setTimeout(5000 * (attempt + 1));
      continue;
    }
    checkProof(results, expected, kind, group);
    console.log(`- ${object} ${kind} 签名、来源和全部对象通过`);
    return;
  }
}

async function run(mode) {
  requireMatch(['local', 'plan', 'verify'].includes(mode), '请选择 local、plan 或 verify');
  const expected = prepare();
  if (mode === 'local') return;
  if (mode === 'plan') {
    checkWorkflow(process.env, REVISION);
    requireMatch(GITHUB_OUTPUT && GH_TOKEN, '缺少证明工作流身份');
  }
  for (const [group, hash] of [['files', MANIFEST_SHA256], ['image', IMAGE_DIGEST.slice(7)]]) {
    for (const [kind, predicate] of Object.entries(predicates)) {
      const create = mode === 'plan' && !(await exists(hash, predicate));
      if (!create) await verify(expected, kind, group, mode === 'verify');
      if (mode === 'plan') appendFileSync(GITHUB_OUTPUT, `${group}-${kind}=${create}\n`);
    }
  }
}

run(process.argv[2]).catch(error => {
  console.error(error instanceof ChannelError ? error.message : '归档、物料清单或证明响应无效，已停止');
  process.exitCode = 1;
});
