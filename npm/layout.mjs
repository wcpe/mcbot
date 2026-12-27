export const main = '@wcpe/mcbot';

// alias 只决定安装目录。两个注册表都按真实包名和完整版本标识归档。
export function layout(release, target = '') {
  const version = target ? `${release}-${target}` : release;
  return {
    version,
    alias: target ? `${main}-${target}` : main,
    tag: target ? `platform-${target}` : 'latest',
    file: `wcpe-mcbot-${version}.tgz`,
  };
}

export function aliasSpec(version) {
  return `npm:${main}@${version}`;
}
