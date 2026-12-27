#!/usr/bin/env bash
# 在仓库根目录运行。只导出本地 OCI 归档，不登录注册表，不写入守护进程的镜像标签。
set -euo pipefail

if [[ $# != 2 && $# != 4 ]]; then
  echo "用法：bash container/build.sh 发行目录 新输出目录 [vX.Y.Z 完整提交号]" >&2
  exit 2
fi
dist=$(realpath -e -- "$1")
out=$2
if [[ -e $out || -L $out ]]; then
  echo "输出路径已存在，拒绝覆盖" >&2
  exit 1
fi
verify=(-dir "$dist")
if [[ $# == 4 ]]; then
  verify+=(-version "$3" -revision "$4")
fi

# 核验整套发行资产，再用已核验的清单复查副本，避免把工作区、配置或凭据交给构建器。
manifest=$(sha256sum < "$dist/manifest.json")
GOWORK=off go run -mod=readonly ./internal/release verify "${verify[@]}"
mkdir -p -- "$(dirname -- "$out")"
stage=$(mktemp -d -- "$(dirname -- "$out")/.mcbot-image.XXXXXXXX")
trap 'rm -rf -- "$stage"' EXIT
mkdir "$stage/context" "$stage/result"
cp -- "$dist/manifest.json" "$stage/manifest.json"
[[ $(sha256sum < "$stage/manifest.json") == "$manifest" ]] || { echo "校验期间清单发生变化" >&2; exit 1; }
version=$(jq -r '.version' "$stage/manifest.json")
revision=$(jq -r '.revision' "$stage/manifest.json")
for arch in amd64 arm64; do
  file="mcbot-linux-$arch"
  install -m 0555 -- "$dist/$file" "$stage/context/$file"
  hash=$(jq -er --arg file "$file" '.assets[] | select(.file == $file) | .sha256' "$stage/manifest.json")
  (cd "$stage/context" && printf '%s  %s\n' "$hash" "$file" | sha256sum -c -)
done
cp -- container/Dockerfile "$stage/context/Dockerfile"
tag="ghcr.io/wcpe/mcbot:${version#v}"
(
  cd "$stage"
  # 固定文件时间并关闭构建器随时间变化的内联证明。工作流对最终索引另做签名和物料证明。
  docker buildx build --network=none --platform linux/amd64,linux/arm64 \
    --build-arg SOURCE_DATE_EPOCH=0 --provenance=false --sbom=false \
    --build-arg "VERSION=$version" --build-arg "REVISION=$revision" --tag "$tag" \
    --metadata-file metadata.json --output type=oci,dest=result/image.tar,rewrite-timestamp=true context
  # 归档文件摘要用于传输校验。镜像引用使用多架构索引摘要，两者不可互换。
  digest=$(jq -er '."containerimage.digest" | select(test("^sha256:[0-9a-f]{64}$"))' metadata.json)
  hash=$(sha256sum < result/image.tar)
  jq -n --arg tag "$tag" --arg digest "$digest" --arg revision "$revision" \
    --arg sha256 "${hash%% *}" '{tag:$tag,digest:$digest,revision:$revision,archiveSHA256:$sha256}' > result/image.json
  cat result/image.json
)
mv -Tn -- "$stage/result" "$out"
[[ ! -e $stage/result ]] || { echo "输出目录发生冲突" >&2; exit 1; }
