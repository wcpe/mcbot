import { createHash, X509Certificate } from 'node:crypto';
import { isDeepStrictEqual } from 'node:util';
import { aliasSpec, layout, main } from './layout.mjs';

export { main };
export const source = 'https://github.com/wcpe/mcbot';
export const registry = 'https://registry.npmjs.org/';
export const githubRegistry = 'https://npm.pkg.github.com/';
const workflow = '.github/workflows/release.yml';
const ref = 'refs/heads/main';
const predicate = 'https://slsa.dev/provenance/v1';

// 只将固定诊断和本地已验证的对象名称写入日志，避免透传 npm 错误和服务端响应。
export class ChannelError extends Error {}
export class RegistryPending extends ChannelError {}

export const npmVisibilityMs = 20 * 60_000;

// 包版本、标签和 tarball 分别传播。预算按单调时钟计算，读请求本身耗时也计入等待。
// 调用方只能传入只读操作，写入、摘要冲突和验签失败均不得重试。
export async function waitForRegistry(client, read, budgetMs = 4 * 60_000) {
  const now = client.now ?? (() => performance.now());
  const start = now();
  let delay = 2000;
  let nextLog = 60_000;
  let pending;
  do {
    try {
      return await read();
    } catch (error) {
      if (!(error instanceof RegistryPending)) throw error;
      pending = error;
    }
    const elapsed = now() - start;
    if (elapsed >= budgetMs) break;
    if (elapsed >= nextLog) {
      console.log(`- ${pending.message}，已等待 ${Math.floor(elapsed / 1000)} 秒`);
      nextLog = elapsed + 60_000;
    }
    await client.wait(Math.min(delay, budgetMs - elapsed));
    delay = Math.min(30_000, delay * 2);
  } while (now() - start < budgetMs);
  throw new ChannelError(`${pending.message}，等待 ${budgetMs / 1000} 秒后仍未同步，请核对后恢复`);
}

export function requireMatch(value, message) {
  if (!value) throw new ChannelError(message);
}

export function checkWorkflow(env, revision, mode = 'publish', channel = '') {
  const historicalPackageResume = channel === 'github' &&
    (mode === 'resume' || (mode === 'publish' && env.MCBOT_RELEASE_MODE === 'resume'));
  requireMatch(env.GITHUB_ACTIONS === 'true' && env.RUNNER_ENVIRONMENT === 'github-hosted' &&
    env.GITHUB_SERVER_URL === 'https://github.com' && env.GITHUB_REPOSITORY === 'wcpe/mcbot' &&
    env.GITHUB_WORKFLOW_REF === `wcpe/mcbot/${workflow}@${ref}` && env.GITHUB_REF === ref &&
    env.GITHUB_EVENT_NAME === 'workflow_dispatch' &&
    (env.GITHUB_SHA === revision || historicalPackageResume),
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
  // GitHub Packages 的 npm 版本表会省略自定义 mcbot 字段。归档本身已经在
  // archives() 中核对修订，且这里继续核对不可变的归档摘要，保留已有内容校验。
  const revisionMatches = url === githubRegistry
    ? (!remote?.mcbot?.revision || remote.mcbot.revision === pkg.mcbot.revision)
    : remote?.mcbot?.revision === pkg.mcbot.revision;
  requireMatch(remote?.name === pkg.name && remote.version === pkg.version &&
    revisionMatches && remote.repository?.url === pkg.repository.url &&
    isDeepStrictEqual(remote.os, pkg.os) && isDeepStrictEqual(remote.cpu, pkg.cpu) &&
    isDeepStrictEqual(remote.optionalDependencies, pkg.optionalDependencies) &&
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
    const matches = audit.verified.filter(v => v.name === name && v.version === version && v.registry === registry);
    const result = matches.length === 1 && matches[0].location === `node_modules/${entry.alias}` ? matches[0] : null;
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

function checkLatest(name, latest, version, tag = 'latest') {
  if (latest === undefined) return;
  // 候选版本始终是正式版。同一核心版本的预发布版更低，构建元数据不改变优先级。
  const match = typeof latest === 'string' &&
    /^(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)(?:-[0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*)?(?:\+[0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*)?$/.exec(latest);
  requireMatch(match, `${name} 无法确认 ${tag} 的版本，停止发布`);
  const candidate = version.split('.').map(BigInt);
  for (const [i, value] of candidate.entries()) {
    const current = BigInt(match[i + 1]);
    requireMatch(current <= value, `${name} 不能回退 ${tag}`);
    if (current < value) return;
  }
}

// 归档版本不可变，标签可以被单独移动。恢复时不能仅凭归档存在就继续更新入口。
function checkPlatformTag(entry, metadata) {
  requireMatch(metadata['dist-tags']?.[entry.tag] === entry.pkg.version,
    `${main} 标签 ${entry.tag} 缺失或发生变化，请核对后恢复`);
}

// 注册表中只有一份版本表。按别名索引本地文件，按真实版本查远端，禁止只按包名去重。
export async function reconcile(entries, mode, client) {
  const wrapper = entries.get(main);
  const platforms = [...entries.values()].filter(e => e !== wrapper);
  const release = wrapper?.pkg?.version;
  requireMatch(/^\d+\.\d+\.\d+$/.test(release) && platforms.length === 5 &&
    ['preview', 'publish', 'verify'].includes(mode), '要求完整的五个平台版本、入口和有效执行模式');
  const ordered = [...platforms, wrapper];
  for (const entry of ordered) {
    const { alias, tag, pkg } = entry;
    const target = entry === wrapper ? '' : `${pkg.os?.[0]}-${pkg.cpu?.[0]}`;
    const expected = layout(release, target);
    requireMatch(entries.get(alias) === entry && alias === expected.alias && tag === expected.tag &&
      pkg.name === main && pkg.version === expected.version &&
      (entry === wrapper || wrapper.pkg.optionalDependencies?.[alias] === aliasSpec(pkg.version)),
    `${main} 的入口、平台版本或发布标签不匹配`);
  }

  const metadata = await client.read(main);
  requireMatch(metadata || client.allowNew, `${main} 尚不可见，请核对作用域和首次建包`);
  const repo = metadata?.repository?.url;
  requireMatch(!repo || repo === wrapper.pkg.repository.url, `${main} 已关联其他仓库`);
  const latest = metadata?.['dist-tags']?.latest;
  const missing = new Set();
  for (const entry of ordered) {
    const { version } = entry.pkg;
    const remote = metadata?.versions[version];
    if (remote) {
      client.validate(entry, remote);
    } else {
      requireMatch(mode !== 'verify', `${main}@${version} 尚未发布`);
      missing.add(entry);
    }
    console.log(`- ${main}@${version} ${remote ? '已有相同内容' : '待补'} ${entry.integrity}`);
  }
  if (missing.size) {
    requireMatch(missing.has(wrapper), '入口已存在但平台版本不完整，停止发布');
    checkLatest(main, latest, release);
    for (const entry of platforms) {
      if (missing.has(entry)) checkLatest(main, metadata?.['dist-tags']?.[entry.tag], release, entry.tag);
    }
  } else if (mode !== 'preview') {
    requireMatch(latest === release, `${main} 入口已存在但 latest 不符，请核对后手动处理`);
  }
  // 历史版本预演允许当前标签已前移。补发或验收当前版本则必须核对所有已存在的平台标签。
  if (mode !== 'preview' || missing.size || latest === release) {
    for (const entry of platforms) {
      if (!missing.has(entry)) checkPlatformTag(entry, metadata);
    }
  }
  function verify(list) {
    if (mode === 'preview') return client.verify(list);
    return waitForRegistry(client, () => client.verify(list));
  }
  const existing = ordered.filter(e => !missing.has(e));
  if (existing.length) await verify(existing);
  if (mode !== 'publish' || !missing.size) return;

  async function publish(entry) {
    const { version } = entry.pkg;
    await client.publish(entry);
    // 写入只做一次。等待版本表与标签同步时，只重复读操作。
    await waitForRegistry(client, async () => {
      const current = await client.read(main);
      const tags = current?.['dist-tags'] ?? {};
      // 入口上传后，旧标签、短暂缺失和目标值都可能出现。平台发布期间仍要求原值不变。
      if (current && tags.latest !== latest) {
        requireMatch(entry === wrapper && (tags.latest === undefined || tags.latest === version),
          '发布期间 latest 变化，停止发布');
      }
      const remote = current?.versions[version];
      if (remote) client.validate(entry, remote);
      if (!remote || tags[entry.tag] !== version) {
        throw new RegistryPending(`${main}@${version} 或标签 ${entry.tag} 尚不可见`);
      }
    }, client.visibilityMs ?? npmVisibilityMs);
  }
  for (const entry of platforms) if (missing.has(entry)) await publish(entry);
  // 恢复期间还可能有新的发布，不能凭之前的快照覆盖更新的入口。
  await verify(platforms);
  const current = await client.read(main);
  requireMatch(current && current['dist-tags']?.latest === latest && !current.versions[release],
    '发布入口前版本或 latest 变化，请重新预检');
  for (const entry of platforms) {
    client.validate(entry, current.versions[entry.pkg.version]);
    checkPlatformTag(entry, current);
  }
  await publish(wrapper);
  await verify([wrapper]);
}
