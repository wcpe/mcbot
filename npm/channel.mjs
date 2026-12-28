import { createHash } from 'node:crypto';
import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import { parseArgs } from 'node:util';
import { archives } from './archives.mjs';
import { consume, githubClient, publicClient } from './client.mjs';
import { ChannelError, reconcile, requireMatch, waitForRegistry } from './publishing.mjs';

async function run() {
  const { values } = parseArgs({ options: {
    mode: { type: 'string', default: 'preview' },
    dir: { type: 'string', default: 'dist' },
    channel: { type: 'string', default: 'npm' },
    packs: { type: 'string' },
  } });
  const base = process.env.INIT_CWD || process.cwd();
  const raw = readFileSync(resolve(base, values.dir, 'manifest.json'));
  const manifest = JSON.parse(raw);
  const { VERSION, REVISION, MANIFEST_SHA256 } = process.env;
  requireMatch(VERSION === manifest.version && REVISION === manifest.revision &&
    /^[0-9a-f]{40}$/.test(REVISION) && /^v\d+\.\d+\.\d+$/.test(VERSION) &&
    manifest.assets.length === 5 && createHash('sha256').update(raw).digest('hex') === MANIFEST_SHA256,
  '候选清单未绑定到已验证的工作流产物');
  const { channel, mode } = values;
  requireMatch(channel === 'npm' || channel === 'github', '未知的包注册表');
  const entries = archives(resolve(base, values.packs ?? '.tmp/packages/' + channel), manifest, channel);
  const token = channel === 'github' ? process.env.GITHUB_PACKAGES_TOKEN : undefined;
  const client = channel === 'github' ? githubClient(mode, REVISION, token) : publicClient(mode, REVISION);
  console.log(`- ${channel} ${VERSION}，源提交 ${REVISION}，清单 ${MANIFEST_SHA256}`);
  await reconcile(entries, mode, client);
  if (mode === 'verify') await waitForRegistry(client, () => consume(entries, manifest, token));
}

run().catch(error => {
  console.error(error instanceof ChannelError ? error.message : '归档、签名数据或安装结果无效，已中止');
  process.exitCode = 1;
});
