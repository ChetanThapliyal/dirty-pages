#!/usr/bin/env bash
# Builds the job VM's template and prints its point. Run on the server, with VIRTAX_API and VIRTAX_API_KEY set.
#   [CPUS=2] [MEMORY=2G] [DISK=20G] [DP=bin/dp] ./scripts/build-template.sh
# DP is the dp program: CGO_ENABLED=0 go build -o bin/dp ./cmd/dp
# Older templates are left alone and listed, so that running jobs keep theirs.
set -euo pipefail
BASE=${BASE:-ghcr.io/actions/actions-runner:2.339.1}
HERE=$(cd "$(dirname "$0")/.." && pwd); L=(--label dp.role=template) M= NET= D= DP=${DP:-$HERE/bin/dp}
[ -x "$DP" ] || { echo "there is no $DP" >&2; exit 1; }
say() { echo "$*" >&2; }
cleanup() {
  [ -z "$M" ] || { vx machine stop "$M" --force --wait; vx machine remove "$M" --disks all; D=; } >/dev/null 2>&1 || true
  [ -z "$D" ] || vx disk remove "$D" >/dev/null 2>&1 || true
  [ -z "$NET" ] || vx network remove "$NET" >/dev/null 2>&1 || true
}
trap cleanup EXIT
NET=$(vx network create --name dp-template "${L[@]}" --json | jq -r .id)
say "fetching $BASE"; D=$(vx disk from-image "$BASE" --name dp-template "${L[@]}" --json | jq -r .id); vx disk wait "$D" >/dev/null 2>&1
vx disk grow "$D" "${DISK:-20G}" >/dev/null 2>&1 || say "the disk stays at the image's size"
M=$(vx machine create "$D" --name dp-template "${L[@]}" --cpus "${CPUS:-2}" --memory "${MEMORY:-2G}" --net "eth0=$NET" --user root --wait --json \
  -- bash -c 'until [ -e /opt/dp/go ]; do sleep 0.1; done; exec /opt/dp/init' 2>/dev/null | jq -r .id)
vx machine exec "$M" -- mkdir -p /opt/dp
for f in init provision dp; do
  [ "$f" = dp ] && src=$DP || src=$HERE/images/runner/$f
  vx machine exec --input "$M" -- bash -c "cat > /opt/dp/$f; chmod 755 /opt/dp/$f" < "$src"
done
say "setting it up"; vx machine exec "$M" -- touch /opt/dp/go
for i in $(seq 180); do vx machine exec "$M" -- test -e /run/dp-ready 2>/dev/null && break; [ "$i" -lt 180 ] || { say "not ready after 3 minutes"; vx machine logs "$M" >&2; exit 1; }; sleep 1; done
P=$(vx machine capture "$M" --name dp-template "${L[@]}" --label "dp.built=$(date +%s)" --label "dp.base=${BASE##*:}" --json | jq -r .id); vx point wait "$P" >/dev/null 2>&1
say "templates now:"; vx point list --label dp.role=template >&2
echo "$P"
