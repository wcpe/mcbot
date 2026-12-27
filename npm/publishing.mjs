import { createHash, X509Certificate } from 'node:crypto';

export const main = '@wcpe/mcbot';
export const source = 'https://github.com/wcpe/mcbot';
export const registry = 'https://registry.npmjs.org/';
export const githubRegistry = 'https://npm.pkg.github.com/';
const workflow = '.github/workflows/release.yml';
const ref = 'refs/heads/main';
const predicate = 'https://slsa.dev/provenance/v1';

// 只将固定诊断和本地已验证的对象名称写入日志，避免透传 npm 错误和服务端响应。
export class ChannelError extends Error {}

export function requireMatch(value, message) {
  if (!value) throw new ChannelError(message);
}

export function checkWorkflow(env, revision) {
  requireMatch(env.GITHUB_ACTIONS === 'true' && env.RUNNER_ENVIRONMENT === 'github-hosted' &&
    env.GITHUB_SERVER_URL === 'https://github.com' && env.GITHUB_REPOSITORY === 'wcpe/mcbot' &&
    env.GITHUB_WORKFLOW_REF === `wcpe/mcbot/${workflow}@${ref}` && env.GITHUB_REF === ref &&
    env.GITHUB_EVENT_NAME === 'workflow_dispatch' && env.GITHUB_SHA === revision,
  '仅允许源仓库 main 的手动工作流在托管运行器发布当前提交');
}

export function checkIdentity(env, revision) {
  checkWorkflow(env, revision);
  requireMatch(env.ACTIONS_ID_TOKEN_REQUEST_URL && env.ACTIONS_ID_TOKEN_REQUEST_TOKEN &&
    !env.NPM_TOKEN && !env.NODE_AUTH_TOKEN && !env.NPM_ID_TOKEN,
  '公共 npm 仅允许 GitHub OIDC 身份');
}

export function checkVersion(entry, remote, url = registry) {
  const { pkg, integrity } = entry;
  const spec = `${pkg.name}@${pkg.version}`;
  requireMatch(remote?.name === pkg.name && remote.version === pkg.version &&
    remote.mcbot?.revision === pkg.mcbot.revision && remote.repository?.url === pkg.repository.url &&
    remote.dist?.integrity === integrity && remote.dist.tarball?.startsWith(url),
  `${spec} 注册表版本、仓库、修订或归档摘要冲突`);
  // GitHub npm 源的归档由 GitHub Artifact Attestations 覆盖，不能假定它提供 npmjs 证明。
  if (url === githubRegistry) return;
  requireMatch(remote.dist.attestations?.provenance?.predicateType === predicate,
    `${spec} 缺少 npm provenance`);
}

// npm audit signatures 负责验签。额外限制签名身份和声明内容，防止误用别的仓库、分支或同名包。
export function checkStatement(entry, statement, signer) {
  const { pkg, data } = entry;
  const spec = `${pkg.name}@${pkg.version}`;
  const { buildDefinition: build, runDetails: run } = statement.predicate ?? {};
  const job = build?.externalParameters?.workflow;
  const [dep] = build?.resolvedDependencies ?? [];
  const [subject] = statement.subject ?? [];
  requireMatch(signer === `URI:${source}/${workflow}@${ref}` &&
    statement.predicateType === predicate && statement.subject?.length === 1 &&
    subject?.name === `pkg:npm/${spec.replace('@', '%40')}` &&
    subject.digest?.sha512 === createHash('sha512').update(data).digest('hex') &&
    job?.repository === source && job.path === workflow && job.ref === ref &&
    build.internalParameters?.github?.event_name === 'workflow_dispatch' &&
    dep?.uri === `git+${source}@${ref}` && dep.digest?.gitCommit === pkg.mcbot.revision &&
    run?.builder?.id === 'https://github.com/actions/runner/github-hosted',
  `${spec} 来源证明的签名身份、提交、工作流或摘要不符`);
  const id = run.metadata?.invocationId;
  requireMatch(typeof id === 'string' && id.startsWith(source + '/actions/runs/') &&
    /^\d+\/attempts\/\d+$/.test(id.slice(source.length + '/actions/runs/'.length)),
  `${spec} 缺少可信工作流记录`);
  return id;
}

export function checkAudit(entries, audit) {
  requireMatch(audit.invalid?.length === 0 && audit.missing?.length === 0 &&
    Array.isArray(audit.verified), 'npm 签名校验未通过');
  for (const entry of entries) {
    const { name, version } = entry.pkg;
    const result = audit.verified.find(v => v.name === name && v.version === version && v.registry === registry);
    const proofs = result?.attestationBundles?.filter(b => b.predicateType === predicate);
    requireMatch(proofs?.length === 1, `${name}@${version} 缺少唯一的已验证来源证明`);
    const { verificationMaterial: material, dsseEnvelope } = proofs[0].bundle;
    const cert = material.certificate ?? material.x509CertificateChain?.certificates[0];
    requireMatch(cert?.rawBytes && dsseEnvelope?.payload, `${name}@${version} 缺少签名证书或声明`);
    const signer = new X509Certificate(Buffer.from(cert.rawBytes, 'base64')).subjectAltName;
    const statement = JSON.parse(Buffer.from(dsseEnvelope.payload, 'base64'));
    const id = checkStatement(entry, statement, signer);
    console.log(`- ${name}@${version} ${entry.integrity}，provenance ${id}`);
  }
}

function checkLatest(name, latest, version) {
  if (latest === undefined) return;
  // 候选版本始终是正式版。同一核心版本的预发布版更低，构建元数据不改变优先级。
  const match = typeof latest === 'string' &&
    /^(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)(?:-[0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*)?(?:\+[0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*)?$/.exec(latest);
  requireMatch(match, `${name} 无法确认 latest 的版本，停止发布`);
  const candidate = version.split('.').map(BigInt);
  for (const [i, value] of candidate.entries()) {
    const current = BigInt(match[i + 1]);
    requireMatch(current <= value, `${name} 不能回退 latest`);
    if (current < value) return;
  }
}

// 先读全套，再按清单顺序补缺。即使上次中断在主包之前，也须重新核验五个真实的下载结果。
export async function reconcile(entries, mode, client) {
  const packages = [...entries.values()];
  const wrapper = entries.get(main);
  const platforms = packages.filter(e => e !== wrapper);
  requireMatch(wrapper && platforms.length === 5 && ['preview', 'publish', 'verify'].includes(mode),
    '要求完整的五个平台包、主包和有效执行模式');
  const ordered = [...platforms, wrapper];
  const missing = new Set();
  const unseen = [];
  for (const entry of ordered) {
    const { name, version } = entry.pkg;
    const metadata = await client.read(name);
    const remote = metadata?.versions?.[version];
    if (remote) {
      client.validate(entry, remote);
    } else {
      if (!metadata && !client.allowNew) unseen.push(name);
      const existing = metadata?.repository?.url;
      requireMatch(!existing || existing === entry.pkg.repository.url, `${name} 已关联其他仓库`);
      requireMatch(mode !== 'verify', `${name}@${version} 尚未发布`);
      checkLatest(name, metadata?.['dist-tags']?.latest, version);
      missing.add(entry);
    }
    console.log(`- ${name}@${version} ${remote ? '已有相同内容' : '待补'} ${entry.integrity}`);
  }
  requireMatch(!unseen.length, unseen.join('、') + ' 尚不可见，请核对作用域和首次建包');
  requireMatch(!missing.size || missing.has(wrapper), '主包已存在但平台包不完整，停止发布');
  const existing = ordered.filter(e => !missing.has(e));
  if (existing.length) await client.verify(existing);
  if (mode !== 'publish' || !missing.size) return;

  async function publish(entry) {
    const { name, version } = entry.pkg;
    await client.publish(entry);
    // 写请求只执行一次。传播延迟只重读，不能把网络中断当成未发布。
    for (let i = 0; i < 6; i++) {
      if (i) await client.wait(i);
      const remote = (await client.read(name))?.versions?.[version];
      if (!remote) continue;
      client.validate(entry, remote);
      return;
    }
    throw new ChannelError(`${name}@${version} 尚不可见，请检查后恢复`);
  }
  for (const item of platforms) if (missing.has(item)) await publish(item);
  await client.verify(platforms);
  await publish(wrapper);
  await client.verify([wrapper]);
}
