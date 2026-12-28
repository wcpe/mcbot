import { spawn } from 'node:child_process';
import { readFileSync } from 'node:fs';
import { createInterface } from 'node:readline';

const [, , binary, address] = process.argv;
const child = spawn(binary, ['-ipc'], { windowsHide: true });
const closed = new Promise((resolve, reject) => {
  child.once('error', reject);
  child.once('close', resolve);
});
child.stderr.pipe(process.stderr);
const timer = setTimeout(() => child.kill(), 15_000);
try {
  if (address) {
    const steps = JSON.parse(readFileSync(new URL('session.json', import.meta.url), 'utf8'));
    const events = createInterface({ input: child.stdout, crlfDelay: Infinity })[Symbol.asyncIterator]();
    for (const [index, { send, want }] of steps.entries()) {
      for (const cmd of send) {
        if (cmd.cmd === 'spawn') cmd.addr = address;
        child.stdin.write(JSON.stringify(cmd) + '\r\n');
      }
      for (const expected of want) {
        const line = await events.next();
        if (line.done) throw new Error('第 ' + (index + 1) + ' 步缺少事件 ' + expected.event);
        // 向公共断言返回实际读到的 JSON，异步请求的先后顺序由测试端按连接和请求核对。
        console.log(JSON.stringify(JSON.parse(line.value)));
      }
    }
    if (!(await events.next()).done) throw new Error('退出后仍收到事件');
  } else {
    // 保留畸形帧的原始字节，避免客户端在发出前替服务端修复输入。
    child.stdout.pipe(process.stdout);
    process.stdin.pipe(child.stdin);
  }
  process.exitCode = (await closed) ?? 2;
} finally {
  clearTimeout(timer);
  if (child.exitCode === null && child.signalCode === null) child.kill();
  await closed;
}
