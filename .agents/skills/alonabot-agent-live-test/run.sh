#!/bin/sh
set -eu
umask 077
src=$(cd "$(dirname "$0")" && pwd -P)
mkdir -p tmp/live
run=$(mktemp -d "$PWD/tmp/live/run.XXXXXXXX")
echo "$run"
ids=${2:?provide categories or failed run directory}
if [ -d "$ids" ]; then
    ids=$(paste -sd, "$ids/failed")
    test -n "$ids" || { echo 'no failed cases' >&2; exit 1; }
fi
repeat=${3:-1}
case $repeat in ''|*[!0-9]*|0*) exit 2;; esac
mkdir "$run/test"
trap 'rm -rf "$run/src"; rm -f "$run/source.tar" "$run/test/live_local_test.go" "$run/test/cases_local_test.go" "$run/host-only"' EXIT
cp "$src/live.go.txt" "$run/test/live_local_test.go"
cp "${LIVE_CASES:-$src}/cases.go.txt" "$run/test/cases_local_test.go"
export GOPROXY=off GOFLAGS=-mod=readonly
# 计划在宿主机执行，仅读取场景登记表。
go vet "$run/test"
LIVE_MODE=plan LIVE_IDS="$ids" go test -p 2 -count=1 -v -run '^TestLive$' "$run/test" >"$run/plan" || { cat "$run/plan"; exit 1; }
cat "$run/plan"
if [ -n "${LIVE_CASES:-}" ]; then
    perl "$LIVE_CASES/report.pl" plan "$run" "$repeat" >"$run/estimate"
    cat "$run/estimate"
    grep -q " plan " "$run/plan" || exit 0
    if ! grep " plan " "$run/plan" | grep -qv -- "-original "; then repeat=1; fi
else
    awk -F= -v n="$repeat" '/estimated_requests=/{print "attempts=" n, "total_estimate=" n*$NF}' "$run/plan"
fi
[ "$1" != plan ] || exit 0
[ "$1" = run ] || exit 2
: "${LIVE_CONFIG:?local connection file required}"
test -s "$LIVE_CONFIG"
if [ -n "${LIVE_CASES:-}" ]; then
    perl "$LIVE_CASES/input.pl" >/dev/null
    git rev-parse HEAD >"$run/versions"
    go list -m github.com/AlonaBot/AlonaBot >>"$run/versions"
fi
arch=$(go env GOARCH)
modules=$(go env GOMODCACHE)
# 按索引列出路径，从工作树读取当前内容，排除已删除文件及未受控文件。
mkdir "$run/src"
git ls-files -z >"$run/tracked"
perl -0lne 'print if -f && !-l' "$run/tracked" >"$run/files"
tar -cf "$run/source.tar" --null -T "$run/files"
tar -xf "$run/source.tar" -C "$run/src"
mkdir "$run/src/livecases"
cp "$run/test/"*_local_test.go "$run/src/livecases/"
chmod -R a+rX "$run/src"
probe="$run/host-only"
printf 'private\n' >"$probe"
: >"$run/failed"
i=1
while [ "$i" -le "$repeat" ]; do
    log="$run/$i.log"
    # 同一个容器先验证，再读取管道。宿主机只保存脱敏后的输出。
    (
    result=0
    if [ -n "${LIVE_CASES:-}" ]; then perl "$LIVE_CASES/input.pl"; else cat "$LIVE_CONFIG"; fi |
    docker run --log-driver=none --pull=never --rm -i --platform "linux/$arch" \
        --read-only --cap-drop ALL --security-opt no-new-privileges --user 65534:65534 \
        --tmpfs /tmp:rw,exec,mode=1777,size=3g -w /src/livecases \
        --mount "type=bind,src=$run/src,dst=/src,readonly" \
        --mount "type=bind,src=$modules,dst=/modules,readonly" \
        --entrypoint /usr/bin/env golang:1.27-alpine -i PATH=/usr/local/go/bin:/usr/bin:/bin \
        HOME=/tmp/home GOCACHE=/tmp/go-build GOTMPDIR=/tmp/go-tmp GOMODCACHE=/modules \
        GOFLAGS=-mod=readonly GOPROXY=off GOTOOLCHAIN=local CGO_ENABLED=0 GOMAXPROCS=1 GOMEMLIMIT=1500MiB \
        LIVE_MODE=run LIVE_IDS="$ids" LIVE_ATTEMPT="$i" LIVE_FISH="${LIVE_FISH:-}" LIVE_ORIGINAL="${LIVE_ORIGINAL:-}" LIVE_PROBE="$probe" /bin/sh -ec '
        test -x /usr/local/go/bin/go && test -w /tmp || exit 70
        test ! -e "$3" && test ! -e "$2" && test ! -e "$LIVE_PROBE" && test ! -e "$1" && test ! -e /var/run/docker.sock || exit 71
        # macOS 的 Docker 文件共享会让 test -w 误报可写，以实际写入判断。
        if (: >/.write-probe) 2>/dev/null || (: >>/src/go.mod) 2>/dev/null; then exit 72; fi
        if (: >/src/.write-probe) 2>/dev/null || (: >/modules/.write-probe) 2>/dev/null; then exit 72; fi
        mkdir "$HOME" "$GOCACHE" "$GOTMPDIR"
        go list -f "{{.Dir}}" github.com/AlonaBot/alonabot-agent </dev/null | grep -qx /src || exit 73
        echo isolation-verified
        go test -p 1 -vet=off -c -o /tmp/live.test . </dev/null
        exec /tmp/live.test -test.v -test.run "^TestLive$"
    ' sh "$LIVE_CONFIG" "$HOME" "${LIVE_JUDGE:-}" || result=$?
    echo "$result" >"$run/$i.exit"
    ) 2>&1 | perl -MJSON::PP -e 'my @keys; for (grep {length} @ARGV) {open my $f,"<",$_ or die; my $k=eval {decode_json(do{local $/;<$f>})->{APIKey}}; die "invalid connection\n" unless defined $k && !ref($k) && length($k) && $k !~ /[\r\n]/; push @keys,$k } $|=1; while(<STDIN>){for my $k (@keys){s/\Q$k\E/[REDACTED]/g} print or die}' "$LIVE_CONFIG" "${LIVE_JUDGE:-}" >"$log"
    if [ -z "${LIVE_CASES:-}" ]; then cat "$log"; fi
    status=$(cat "$run/$i.exit")
    grep -qx isolation-verified "$log" || exit 1
    awk '/^    --- FAIL: TestLive\//{sub(/^TestLive\//,"",$3);print $3}' "$log" >>"$run/failed"
    test "$(grep -Ec '^    --- (PASS|FAIL|SKIP): TestLive/' "$log")" = "$(grep -c ' plan ' "$run/plan")" || exit 1
    if [ "$status" != 0 ]; then grep -q '^    --- FAIL: TestLive/' "$log" || exit "$status"; fi
    i=$((i+1))
done
sort -u -o "$run/failed" "$run/failed"
if [ -n "${LIVE_CASES:-}" ]; then
    perl "$LIVE_CASES/report.pl" summary "$run" "$repeat" >"$run/summary"
else
    awk '/^    --- (PASS|FAIL): TestLive\//{n[$3]++;ok[$3]+=($2=="PASS:")} END{for(id in n)print id,ok[id] "/" n[id],100*ok[id]/n[id] "%"}' "$run"/*.log >"$run/summary"
fi
cat "$run/summary"
test ! -s "$run/failed"
