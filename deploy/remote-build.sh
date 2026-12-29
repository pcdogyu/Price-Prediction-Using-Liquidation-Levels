#!/usr/bin/env bash
# Optional remote build for publish-linux.ps1. The live checkout is only
# advanced by unified-upgrade.sh after it verifies the binary package.
set -euo pipefail
umask 022
revision=$1 branch=$2 app=$3 arch=$4
[[ "$revision" =~ ^[0-9a-f]{40}$ && "$arch" =~ ^(amd64|arm64)$ ]]
cd "$app/source"
git fetch -q origin "$branch"
test "$(git rev-parse FETCH_HEAD)" = "$revision"
test -z "$(git status --porcelain)"
git merge-base --is-ancestor HEAD "$revision"

stage=$(mktemp -d /var/tmp/liquidation-build.XXXXXXXX)
trap 'rm -rf -- "$stage"' EXIT
chmod 711 "$stage"
mkdir "$stage/src" "$stage/out" "$stage/tmp"
git archive "$revision" | tar -x -C "$stage/src"
chown liquidation:liquidation "$stage/out" "$stage/tmp"
cd "$stage/src"
low() { runuser -u liquidation -- env GOMAXPROCS=1 GOMEMLIMIT=480MiB GOTMPDIR="$stage/tmp" nice -n 15 "$@"; }
low go test -p 1 ./...
low go vet -p 1 ./...
stamp=$(date -u +%FT%TZ)
pkg=github.com/pcdogyu/price-prediction-liquidation-levels/internal/httpapi
flags="-s -w -X $pkg.BuildTime=$stamp -X $pkg.BuildRevision=$revision -X $pkg.BuildBranch=$branch"
low env CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go build -p 1 -buildvcs=false -trimpath -ldflags="$flags" -o "$stage/out/liquidation-predictor" ./cmd/server
low env CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go build -p 1 -buildvcs=false -trimpath -ldflags="$flags" -o "$stage/out/market-collector" ./cmd/market-collector
cd "$stage/out"
cat > manifest.txt <<EOF
revision=$revision
branch=$branch
architecture=$arch
go_version=$(go version)
build_time=$stamp
liquidation_predictor_sha256=$(sha256sum liquidation-predictor | cut -d' ' -f1)
market_collector_sha256=$(sha256sum market-collector | cut -d' ' -f1)
EOF
archive="$stage/liquidation-predictor-$revision-linux.tar.gz"
nice -n 15 tar -czf "$archive" liquidation-predictor market-collector manifest.txt
digest=$(sha256sum "$archive" | cut -d' ' -f1)
bash "$stage/src/deploy/unified-upgrade.sh" "$revision" "$branch" "$app" "$archive" "$digest"
