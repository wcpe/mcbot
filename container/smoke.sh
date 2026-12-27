#!/usr/bin/env bash
# 在本机 Docker 上验证已知来源的镜像。只允许本地归档或调用方已拉取的固定摘要。
set -euo pipefail
fail() { echo "$*" >&2; exit 1; }
if [[ $# -lt 3 || $# -gt 4 ]]; then
  echo "用法：bash container/smoke.sh 发行目录 归档目录或sha256摘要 linux/amd64或linux/arm64 [静态QEMU路径]" >&2
  exit 2
fi
dist=$1
input=$2
target=$3
[[ $target == linux/amd64 || $target == linux/arm64 ]] || fail "不支持的目标平台"
GOWORK=off go run -mod=readonly ./internal/release verify -dir "$dist" -target "$target"
version=$(jq -r '.version' "$dist/manifest.json")
revision=$(jq -r '.revision' "$dist/manifest.json")
protocol=$(jq -r '.mcprotoVersion' "$dist/manifest.json")
repository=ghcr.io/wcpe/mcbot
tag="$repository:${version#v}"
if [[ $input == sha256:* ]]; then
  digest=$input
else
  meta="$input/image.json"
  digest=$(jq -er --arg tag "$tag" --arg rev "$revision" \
    'select(.tag == $tag and .revision == $rev) | .digest' "$meta") || fail "镜像版本或修订不匹配"
  hash=$(sha256sum < "$input/image.tar")
  [[ ${hash%% *} == "$(jq -r '.archiveSHA256' "$meta")" ]] || fail "镜像归档校验失败"
fi
[[ $digest =~ ^sha256:[0-9a-f]{64}$ ]] || fail "需要完整的多架构索引摘要"
ref="$repository@$digest"
if [[ $input != sha256:* ]]; then
  # 即使本机已经缓存目标摘要，也要确认传入的归档确实指向该索引和标签。
  tar -xOf "$input/image.tar" index.json | jq -e --arg d "$digest" --arg t "$tag" '
    .manifests | length == 1 and .[0].digest == $d and
    .[0].annotations["io.containerd.image.name"] == $t
  ' >/dev/null || fail "归档中的镜像摘要或标签与记录不符"
  index=$(tar -xOf "$input/image.tar" "blobs/sha256/${digest#sha256:}" | sha256sum)
  [[ sha256:${index%% *} == "$digest" ]] || fail "多架构索引校验失败"
fi
if [[ $input != sha256:* ]] && ! docker image inspect "$ref" >/dev/null 2>&1; then
  # 本机可能已有其他人构建或拉取的同名标签，不能让导入动作覆盖它。
  if docker image inspect "$tag" >/dev/null 2>&1; then
    fail "本机同名标签指向其他镜像，请在独立的 Docker 环境中验证"
  fi
  docker image load --input "$input/image.tar"
fi

image=$(docker image inspect --platform "$target" "$ref")
jq -e --arg version "$version" --arg rev "$revision" --arg target "$target" '
  .[0] | (.Os + "/" + .Architecture == $target) and
  (.Config | .User == "65532:65532" and .Entrypoint == ["/mcbot"] and .Cmd == ["-ipc"] and
    .StopSignal == "SIGTERM" and .Labels["org.opencontainers.image.source"] == "https://github.com/wcpe/mcbot" and
    .Labels["org.opencontainers.image.version"] == $version and .Labels["org.opencontainers.image.revision"] == $rev)
' <<< "$image" >/dev/null || fail "镜像平台、入口、用户或标签不符"

tmp=$(mktemp -d)
cid=
cleanup() {
  if [[ -n $cid ]]; then docker rm -f "$cid" >/dev/null 2>&1 || true; fi
  if [[ -s $tmp/run.cid ]]; then docker rm -f "$(cat "$tmp/run.cid")" >/dev/null 2>&1 || true; fi
  rm -rf -- "$tmp"
}
trap cleanup EXIT
mkdir "$tmp/config"
opts=(--platform "$target" --pull=never --init --network none --read-only --cap-drop ALL
  --security-opt no-new-privileges --mount "type=bind,src=$tmp/config,dst=/etc/mcbot,readonly")
entry=("$ref")
ipc=()
mode=原生
host=$(docker version --format '{{.Server.Os}}/{{.Server.Arch}}')
if [[ $host != "$target" ]]; then
  [[ -n ${4:-} ]] || fail "宿主平台不符，禁止把模拟执行记作原生验证"
  mode=QEMU模拟
  # 模拟器仅只读挂载到测试容器，既不进入镜像也不改变宿主机的 binfmt 注册。
  opts+=(--mount "type=bind,src=$(realpath -e -- "$4"),dst=/qemu,readonly" --entrypoint /qemu)
  entry+=(/mcbot)
  ipc=(-ipc)
fi
run() {
  # 超时中断 Docker CLI 时仍可回收这次运行的容器。
  rm -f -- "$tmp/run.cid"
  timeout -k 3 30 docker run --cidfile "$tmp/run.cid" --rm -i "${opts[@]}" "${entry[@]}" "$@"
}

cid=$(docker create -i "${opts[@]}" "${entry[@]}" "${ipc[@]}")
docker inspect "$cid" | jq -e '.[0] | .HostConfig.ReadonlyRootfs and
  any(.Mounts[]; .Destination == "/etc/mcbot" and .RW == false)' >/dev/null || fail "配置挂载可写"
docker cp "$cid:/mcbot" "$tmp/mcbot"
cmp -s "$dist/mcbot-linux-${target#linux/}" "$tmp/mcbot" || fail "镜像内程序与发行文件不一致"

for i in 1 2; do
  run version --json </dev/null > "$tmp/version-$i"
  jq -se --arg v "$version" --arg rev "$revision" --arg t "$target" --arg proto "$protocol" '
    length == 1 and (.[0] |
    .version == $v and .moduleVersion == $v and .build == "release" and
    .mcprotoVersion == $proto and .mcprotoReplaced == false and
    .revision == $rev and .modified == false and (.goos + "/" + .goarch == $t))
  ' "$tmp/version-$i" >/dev/null || fail "容器程序报告的版本或平台不正确"
done
cmp "$tmp/version-1" "$tmp/version-2"
printf '%s\n' '{"cmd":"ping"}' '{"cmd":"quit"}' | run "${ipc[@]}" > "$tmp/events"
jq -se 'map(.event) == ["ready","pong","exiting"]' "$tmp/events" >/dev/null || fail "IPC 事件异常"
status=0
run -protocol invalid </dev/null > "$tmp/stdout" 2> "$tmp/stderr" || status=$?
[[ $status == 2 && ! -s $tmp/stdout && -s $tmp/stderr ]] || fail "参数错误退出码或标准流异常"

# 保持标准输入开启，确认是 TERM 结束进程。不能用 EOF 或 docker stop 超时后的强杀冒充成功。
docker start "$cid" >/dev/null
deadline=$((SECONDS + 15))
until docker logs "$cid" | jq -se 'map(.event) == ["ready"]' >/dev/null; do
  (( SECONDS < deadline )) || fail "IPC 未就绪"
  sleep 0.1
done
start=$(date +%s%3N)
timeout 5 docker kill --signal TERM "$cid" >/dev/null
status=$(timeout 5 docker wait "$cid") || fail "SIGTERM 后未及时退出"
ms=$(( $(date +%s%3N) - start ))
[[ $status == 143 && $ms -lt 5000 ]] || fail "SIGTERM 退出异常，状态 $status，耗时 $ms ms"
printf '%s %s %s %s %s IPC=0 参数错误=2 TERM=%s 耗时=%sms\n' "$mode" "$target" "$version" "$revision" "$ref" "$status" "$ms"
