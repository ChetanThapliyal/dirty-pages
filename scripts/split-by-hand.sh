#!/usr/bin/env bash
# Splits a running VM by hand, the way `dp split` will. Run on the server: ./split-by-hand.sh MACHINE NETWORK [copies]
# MACHINE runs Docker with a Postgres container `pg` holding table t. Each copy counts and hashes its share of the rows.
set -euo pipefail
export M=$1 NET=$2 N=${3:-4} TAG=sp-$$ TMP; TMP=$(mktemp -d); POINT=
now() { echo $((${EPOCHREALTIME/./} / 1000)); }
cleanup() {
  set +e
  for f in $(ls "$TMP"/m.* 2>/dev/null); do { m=$(cat "$f"); vx machine stop "$m" --force --wait; vx machine remove "$m" --disks all; } >/dev/null 2>&1 & done; wait
  [ -n "$POINT" ] && vx point remove "$POINT" >/dev/null 2>&1
  for f in $(ls "$TMP"/n.* 2>/dev/null); do vx network remove "$(cat "$f")" >/dev/null 2>&1; done
  vx machine exec "$M" -- bash -c 'echo 1 > /sys/fs/cgroup/fake-runner/cgroup.kill; echo 0 > /sys/fs/cgroup/fake-runner/cgroup.freeze; pkill -f ticker-gap; rm -f /tmp/gap /tmp/ticker-gap.py' 2>/dev/null
  rm -r "$TMP"
}
trap cleanup EXIT
inside() { local m=$1; shift; vx machine exec "$m" -- "$@"; }
sql() { inside "$1" docker exec pg psql -U postgres -Atc "$2"; }

# In the original: a stand-in runner, and a ticker that records the longest gap between two 2 ms ticks.
inside "$M" bash -c 'mkdir -p /sys/fs/cgroup/fake-runner; (echo $BASHPID > /sys/fs/cgroup/fake-runner/cgroup.procs; exec setsid sleep 600) >/dev/null 2>&1 </dev/null &
cat > /tmp/ticker-gap.py <<E
import time
worst=0; last=time.monotonic()
while True:
  time.sleep(0.002); t=time.monotonic()
  if t-last>worst: worst=t-last; open("/tmp/gap","w").write(f"{worst*1000:.0f}")
  last=t
E
setsid python3 /tmp/ticker-gap.py >/dev/null 2>&1 </dev/null &'
sleep 2; echo "longest gap before the split: $(inside "$M" cat /tmp/gap) ms"; inside "$M" rm /tmp/gap
START=$(sql "$M" "select pg_postmaster_start_time()"); MEM0=$(free -m | awk '/Mem/{print $7}')

t0=$(now)
inside "$M" bash -c 'cd /sys/fs/cgroup/fake-runner; echo 1 > cgroup.freeze; until grep -q "frozen 1" cgroup.events; do :; done'
POINT=$(vx machine capture "$M" --name "$TAG" --json | jq -r .id); t1=$(now)
# Thaw only once the point is ready: `capture` returns before the instant is taken, and nothing else tells when it was.
vx point wait "$POINT" >/dev/null 2>&1; t2=$(now)
inside "$M" bash -c 'echo 0 > /sys/fs/cgroup/fake-runner/cgroup.freeze'; t3=$(now)
echo "original: point ready after $((t2-t0)) ms, runner frozen for $((t3-t0)) ms"
PDISK=$(vx point get "$POINT" --json | jq -r '.disks[]|select(.name=="boot")|.disk')

copy() {
  local i=$1 net d m a b r; a=$(now)
  net=$(vx network create --name "$TAG" --json | jq -r .id); echo "$net" > "$TMP/n.$i"
  d=$(vx disk copy "$PDISK" --name "$TAG-$i" --json | jq -r .id); vx disk wait "$d" >/dev/null 2>&1
  m=$(vx machine create "$d" --point "$POINT" --name "$TAG-$i" --net "eth0=$net" --egress eth0=none --wait --json 2>/dev/null | jq -r .id); echo "$m" > "$TMP/m.$i"
  r=$(inside "$m" bash -c 'cd /sys/fs/cgroup/fake-runner; f=$(grep -o "frozen ." cgroup.events); p=$(wc -l < cgroup.procs); echo 1 > cgroup.kill; while [ -s cgroup.procs ]; do :; done
    tr -d - < /proc/sys/kernel/random/uuid > /etc/machine-id; echo "$f, $p process killed, id $(cut -c1-8 /etc/machine-id)"'); b=$(now)
  echo "$(sql "$m" "select count(*), sum(hashtext(v)::bigint) from t where id % $N = $((i-1))")" > "$TMP/r.$i"
  [ "$(sql "$m" "select pg_postmaster_start_time()")" = "$START" ] && pg="same Postgres process" || pg="POSTGRES RESTARTED"
  inside "$m" docker run --rm alpine true && dk="new container ok" || dk="NEW CONTAINER FAILED"
  echo "copy $i: ready $((b-a)) ms, done $(( $(now)-a )) ms | runner $r | $pg | $dk | rows $(cut -d'|' -f1 "$TMP/r.$i")"
}
pids=(); for i in $(seq "$N"); do copy "$i" & pids+=($!); done; bad=0; for p in "${pids[@]}"; do wait "$p" || bad=1; done; t4=$(now)
echo "all $N copies done $((t4-t0)) ms after the split began (failed: $bad)"
echo "server memory available: $MEM0 MB before, $(free -m | awk '/Mem/{print $7}') MB with $N copies"
echo "copies' total:   $(awk -F'|' '{c+=$1; s+=$2} END {printf "%d|%d", c, s}' "$TMP"/r.*)"
echo "original's total: $(sql "$M" "select count(*), sum(hashtext(v)::bigint) from t")"
echo "original: longest gap during the split $(inside "$M" cat /tmp/gap) ms; stand-in runner alive: $(inside "$M" bash -c 'wc -l < /sys/fs/cgroup/fake-runner/cgroup.procs; grep -o "frozen ." /sys/fs/cgroup/fake-runner/cgroup.events' | xargs)"
# Control for "a copy cannot reach the original": a copy on the SAME network can, although blocked.
IP=$(inside "$M" hostname -I | awk '{print $1}')
d=$(vx disk copy "$PDISK" --name "$TAG-c" --json | jq -r .id); vx disk wait "$d" >/dev/null 2>&1
c=$(vx machine create "$d" --point "$POINT" --name "$TAG-c" --net "eth0=$NET" --egress eth0=none --wait --json 2>/dev/null | jq -r .id); echo "$c" > "$TMP/m.c"
for w in "own network:$(cat "$TMP/m.1")" "original's network:$c"; do
  inside "${w##*:}" timeout 4 bash -c "echo > /dev/tcp/$IP/5432" 2>/dev/null && r=reached || r="not reached"; echo "original's Postgres from a blocked copy on ${w%%:*}: $r"; done
