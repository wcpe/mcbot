#!/usr/bin/env bash
# 仅复制已经过双架构测试的 OCI 索引，上传前后都比较不可变摘要。
set -euo pipefail
fail() { echo "$*" >&2; exit 1; }
mode=${1:-}
[[ $mode == preview || $mode == publish || $mode == verify ]] || fail '需要 preview、publish 或 verify'
[[ $VERSION =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ && $REVISION =~ ^[a-f0-9]{40}$ &&
  $IMAGE_DIGEST =~ ^sha256:[a-f0-9]{64}$ ]] || fail '版本、提交或镜像摘要无效'
repository=ghcr.io/wcpe/mcbot
tag="$repository:${VERSION#v}"
ref="$repository@$IMAGE_DIGEST"
if [[ $mode == publish ]]; then
  [[ $GITHUB_REPOSITORY == wcpe/mcbot && $GITHUB_EVENT_NAME == workflow_dispatch &&
    $GITHUB_REF == refs/heads/main && $GITHUB_SHA == "$REVISION" &&
    $GITHUB_WORKFLOW_REF == wcpe/mcbot/.github/workflows/release.yml@refs/heads/main ]] ||
    fail '仅允许从源仓库 main 手动发布当前提交'
  archive=.tmp/image/image.tar
  sum=$(sha256sum < "$archive")
  jq -e --arg tag "$tag" --arg rev "$REVISION" --arg digest "$IMAGE_DIGEST" --arg hash "${sum%% *}" '
    .revision == $rev and .tag == $tag and .digest == $digest and .archiveSHA256 == $hash
  ' .tmp/image/image.json >/dev/null || fail "$tag 归档元数据冲突"
  [[ $(oras resolve --oci-layout "$archive@$IMAGE_DIGEST") == "$IMAGE_DIGEST" ]] || fail "$ref 不在归档中"
fi

# 登录配置只在本步骤存在。消费任务只得到读权限，容器内不注入工作流身份。
tmp=$(mktemp -d)
trap 'rm -rf -- "$tmp"' EXIT
if [[ $mode == verify ]]; then
  [[ $TARGET == linux/amd64 || $TARGET == linux/arm64 ]] || fail '消费平台错误'
  # --config 会切换上下文存储。先锁定运行器的本地套接字，让拉取和后续验收使用同一实例。
  [[ ${DOCKER_HOST:-} == unix:///* ]] || fail 'GHCR 验收需要显式指定本地 Docker 套接字 DOCKER_HOST'
  unset DOCKER_CONTEXT
  printf '%s' "$GHCR_TOKEN" | docker --config "$tmp" login ghcr.io --username "$GITHUB_ACTOR" --password-stdin >/dev/null
  unset GHCR_TOKEN
  docker --config "$tmp" pull --platform "$TARGET" "$ref" >/dev/null
  bash container/smoke.sh dist "$IMAGE_DIGEST" "$TARGET"
  exit 0
fi
auth="$tmp/auth.json"
printf '%s' "$GHCR_TOKEN" | oras login ghcr.io --registry-config "$auth" --username "$GITHUB_ACTOR" --password-stdin >/dev/null
unset GHCR_TOKEN
lookup() {
  local remote
  if remote=$(oras resolve --registry-config "$auth" "$tag" 2>"$tmp/error"); then
    [[ $remote == "$IMAGE_DIGEST" ]] || fail "$tag 已指向其他摘要，拒绝覆盖"
    echo "- $tag 已核对 $ref"
    return 0
  fi
  # 只有明确不存在才允许上传。登录错误、限流和网络故障都不能当成缺项。
  grep -Eq '(: not found|MANIFEST_UNKNOWN|manifest unknown)$' "$tmp/error" ||
    fail "$tag 无法确认远端摘要，检查读取权限和连接"
  return 1
}
if lookup; then exit 0; fi
echo "- $tag 待补 $ref"
[[ $mode == publish ]] || exit 0
oras cp --from-oci-layout --to-registry-config "$auth" "$archive@$IMAGE_DIGEST" "$tag" >"$tmp/copy.log" 2>&1 ||
  fail "$tag 写入未确认，请核对后再恢复"
for delay in 0 2 5 10; do
  sleep "$delay"
  if lookup; then exit 0; fi
done
fail "$tag 上传后仍不可见，停止重复写入"
