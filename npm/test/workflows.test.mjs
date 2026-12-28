import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import { fileURLToPath } from 'node:url';
import test from 'node:test';
import { npmVisibilityMs } from '../publishing.mjs';

function load(name) {
  const file = fileURLToPath(new URL(`../../.github/workflows/${name}.yml`, import.meta.url));
  return JSON.parse(execFileSync('yq', ['-o=json', 'explode(.)', file]));
}

test('Linux 构建所有发行文件，仅 Windows 和 Linux 需要对应系统的运行器', () => {
  const ci = load('ci');
  assert.match(ci.jobs.bundle['runs-on'], /^ubuntu-/);
  const matrix = ci.jobs.native.strategy.matrix.include;
  assert.deepEqual(matrix.map(p => p.target).sort(), ['linux/amd64', 'linux/arm64', 'windows/amd64']);
  for (const { runner, target } of matrix) {
    assert.match(runner, target.startsWith('linux/') ? /^ubuntu-/ : /^windows-/);
  }
});

test('GHCR 双架构只读验收显式指定 Docker 套接字', () => {
  const { jobs } = load('release');
  const check = jobs['ghcr-check'];
  const setup = check.steps.find(s => s.uses?.startsWith('docker/setup-docker-action@'));
  assert.equal(setup.with['set-host'], true);
  assert.deepEqual(check.strategy.matrix.include.map(m => m.target).sort(), ['linux/amd64', 'linux/arm64']);
});

test('npm 任务覆盖六次传播等待和独立验收的两次安装', () => {
  const { jobs } = load('release');
  assert.ok(jobs['npm-publish']['timeout-minutes'] * 60_000 >= 6 * npmVisibilityMs + 30 * 60_000);
  assert.ok(jobs['npm-check']['timeout-minutes'] >= 2 * 4 + 3 * 3 + 5);
});

test('所有 PR 和可复用检查保持只读，发布权限按任务白名单逐项核对', () => {
  const ci = load('ci');
  const release = load('release');
  const read = { contents: 'read' };
  assert.deepEqual(Object.keys(ci.on).sort(), ['pull_request', 'workflow_call']);
  assert.deepEqual(Object.keys(release.on), ['workflow_dispatch']);
  for (const pipeline of [ci, release]) assert.deepEqual(pipeline.permissions, read);
  for (const job of Object.values(ci.jobs)) assert.deepEqual(job.permissions ?? ci.permissions, read);
  const allowed = {
    publish: { contents: 'write' },
    'npm-publish': { ...read, 'id-token': 'write' },
    attest: { ...read, 'id-token': 'write', attestations: 'write' },
    summary: {},
  };
  for (const name of ['packages', 'ghcr']) {
    allowed[name + '-publish'] = { ...read, packages: 'write' };
    for (const role of ['plan', 'check']) allowed[`${name}-${role}`] = { ...read, packages: 'read' };
  }
  for (const [name, job] of Object.entries(release.jobs)) {
    assert.deepEqual(job.permissions ?? release.permissions, allowed[name] ?? read, name);
    for (const { uses } of job.steps ?? []) if (uses) assert.match(uses, /@[0-9a-f]{40}$/);
  }
  for (const job of Object.keys(allowed)) assert.ok(release.jobs[job]);
  assert.deepEqual(release.jobs.validate.uses, './.github/workflows/ci.yml');
  assert.ok(release.jobs.publish.needs.includes('attest'));
  assert.match(release.jobs.plan.steps.find(s => s.name === '防止将历史目标标记为当前工作流提交').if, /github_packages/);
  assert.match(release.jobs.publish.if, /inputs\.github_packages/);
  assert.match(release.jobs['packages-publish'].steps.find(s => s.name === '写入前再次确认主线和已发布标签').run, /CHANNEL.*github/);
  assert.match(release.jobs['packages-publish'].steps.find(s => s.name === '写入前再次确认主线和已发布标签').run, /REVISION/);
  assert.equal(release.jobs['packages-publish'].env.MCBOT_RELEASE_MODE, '${{ inputs.mode }}');
  assert.equal(release.jobs.attest.environment, 'release');
  const proofs = release.jobs.attest.steps.filter(s => s.uses?.startsWith('actions/attest@'));
  assert.equal(proofs.length, 4);
  assert.equal(proofs.filter(s => s.with['sbom-path']).length, 2);
  assert.equal(proofs.filter(s => s.with['subject-checksums']).length, 2);
  assert.equal(proofs.filter(s => s.with['subject-name'] === 'ghcr.io/wcpe/mcbot' && s.with['subject-digest']).length, 2);
  assert.ok(proofs.every(s => !s.with['push-to-registry']));
  for (const [channel, input] of [['npm', 'npm'], ['packages', 'github_packages'], ['ghcr', 'ghcr']]) {
    assert.equal(release.on.workflow_dispatch.inputs[input].default, false);
    const write = release.jobs[channel + '-publish'];
    assert.equal(write.environment, 'release');
    assert.equal(write['runs-on'], 'ubuntu-24.04');
    assert.equal(write.env.CHANNEL_MODE, 'publish');
    assert.ok(write.needs.includes('publish') && write.needs.includes(channel + '-plan'));
    assert.equal(release.jobs[channel + '-plan'].env.CHANNEL_MODE, 'preview');
    const check = release.jobs[channel + '-check'];
    assert.ok(check.needs.includes(channel + '-publish'));
    if (channel !== 'ghcr') assert.equal(check.env.CHANNEL_MODE, 'verify');
  }
});
