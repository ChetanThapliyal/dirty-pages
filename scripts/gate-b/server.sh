#!/usr/bin/env bash
# Runs on the server. Boots a job VM, starts GitHub's runner in it with the just-in-time config read from standard input,
# waits for the job to reach its split step, splits it, and hands the result back. ./server.sh [copies] [extra freeze seconds]
# TEMPLATE=<point> starts the job VM from the template instead of the plain image.
set -euo pipefail
N=${1:-4} EXTRA=${2:-0} TAG=rj-$$ TMP=$(mktemp -d) POINT= M= NET=
read -r JIT
now() { echo $((${EPOCHREALTIME/./} / 1000)); }
inside() { local m=$1; shift; vx machine exec "$m" -- "$@"; }
gone() { vx machine stop "$1" --force --wait; vx machine remove "$1" --disks all; }
cleanup() {
  set +e
  for f in $(ls "$TMP"/m.* 2>/dev/null); do gone "$(cat "$f")" >/dev/null 2>&1 & done; [ -n "$M" ] && gone "$M" >/dev/null 2>&1 & wait
  [ -n "$POINT" ] && vx point remove "$POINT" >/dev/null 2>&1
  for n in "$NET" $(cat "$TMP"/n.* 2>/dev/null); do vx network remove "$n" >/dev/null 2>&1; done
  sudo rm -rf "$TMP"
}
trap cleanup EXIT

NET=$(vx network create --name "$TAG" --json | jq -r .id)
T0=$(now)
if [ -n "${TEMPLATE:-}" ]; then
  D=$(vx disk copy "$(vx point get "$TEMPLATE" --json | jq -r '.disks[]|select(.name=="boot")|.disk')" --name "$TAG" --json | jq -r .id); vx disk wait "$D" >/dev/null 2>&1
  M=$(vx machine create "$D" --point "$TEMPLATE" --name "$TAG" --net "eth0=$NET" --wait --json 2>/dev/null | jq -r .id)
else
D=$(vx disk from-image ghcr.io/actions/actions-runner:latest --name "$TAG" --json | jq -r .id); vx disk wait "$D" >/dev/null 2>&1
M=$(vx machine create "$D" --name "$TAG" --cpus 2 --memory 2G --net "eth0=$NET" --user root --wait --json -- bash -c '
  mount -t cgroup2 cgroup2 /sys/fs/cgroup; mkdir -p -m 700 /run/user/0 /run/user/1001; chown runner /run/user/1001
  apt-get update -qq && apt-get install -y -qq iptables iproute2; dockerd & while :; do wait -n || sleep 1; done' 2>/dev/null | jq -r .id)
for i in $(seq 120); do inside "$M" docker info >/dev/null 2>&1 && break; sleep 1; done
fi
inside "$M" docker info >/dev/null; echo "job VM with Docker answering: $(( $(now)-T0 )) ms"
ORIG_TAPS=$(ip -br link | grep -o '^virtax-x[^ @]*' | paste -sd'|')
printf '%s\n' "$JIT" | vx machine exec --input --user runner --cwd /home/runner --env HOME=/home/runner "$M" -- bash -c \
  'read -r J; ACTIONS_RUNNER_INPUT_JITCONFIG="$J" setsid ./run.sh >/tmp/runner.log 2>&1 </dev/null &'
echo "runner started"; for i in $(seq 180); do inside "$M" test -e /tmp/dp/ready && break; sleep 1; done
inside "$M" test -e /tmp/dp/ready || { echo "the job never reached its split"; inside "$M" tail -40 /tmp/runner.log; exit 1; }
sleep 2; echo "job is waiting at its split"; TOKEN=$(inside "$M" cat /tmp/dp/token)
# A stand-in for our agent: a command we stay connected to, frozen together with the runner.
coproc AGENT { vx machine exec --input "$M" -- bash -c 'exec -a dp-agent bash -c "echo \$\$ > /tmp/dp/agent.pid; while read -r l; do echo \"agent heard \$l\"; done"' 2>/dev/null; }
echo "before" >&"${AGENT[1]}"; read -r -t 5 l <&"${AGENT[0]}"; echo "$l"
sudo tcpdump -Z root -i any -nn -U -w "$TMP/p" 'src net 10.64.0.0/10' 2>"$TMP/err" & sleep 1

t0=$(now)
# Freeze only the chain from the waiting step up to run.sh. What the job left in the background keeps running.
inside "$M" bash -c 'F=/sys/fs/cgroup/dp-runner; mkdir -p $F; p=$(cat /tmp/dp/step.pid)
  while [ "$p" -gt 1 ]; do echo "$p" > $F/cgroup.procs; echo "  freezing $(tr "\0" " " < /proc/$p/cmdline | cut -c1-90)"; p=$(awk "/^PPid/{print \$2}" /proc/$p/status); done
  cat /tmp/dp/agent.pid > $F/cgroup.procs; echo 1 > $F/cgroup.freeze; until grep -q "frozen 1" $F/cgroup.events; do :; done
  for q in $(pgrep "Runner\."); do grep -q dp-runner /proc/$q/cgroup || echo "  NOT FROZEN: $q"; done'
POINT=$(vx machine capture "$M" --name "$TAG" --json | jq -r .id); vx point wait "$POINT" >/dev/null 2>&1; t1=$(now)
[ "$EXTRA" = 0 ] || sleep "$EXTRA"
inside "$M" bash -c 'echo 0 > /sys/fs/cgroup/dp-runner/cgroup.freeze'; t2=$(now)
echo "point ready after $((t1-t0)) ms, runner frozen for $((t2-t0)) ms"
echo "after" >&"${AGENT[1]}"; read -r -t 5 l <&"${AGENT[0]}" && echo "$l the thaw" || echo "THE AGENT'S CONNECTION BROKE"
PDISK=$(vx point get "$POINT" --json | jq -r '.disks[]|select(.name=="boot")|.disk')

copy() {
  local i=$1 net d m a b k r bg; a=$(now)
  net=$(vx network create --name "$TAG" --json | jq -r .id); echo "$net" > "$TMP/n.$i"
  d=$(vx disk copy "$PDISK" --name "$TAG-$i" --json | jq -r .id); vx disk wait "$d" >/dev/null 2>&1
  m=$(vx machine create "$d" --point "$POINT" --name "$TAG-$i" --net "eth0=$net" --egress eth0=none --wait --json 2>/dev/null | jq -r .id); echo "$m" > "$TMP/m.$i"
  k=$(inside "$m" bash -c 'cd /sys/fs/cgroup/dp-runner; f=$(grep -o "frozen ." cgroup.events); p=$(wc -l < cgroup.procs); t=${EPOCHREALTIME/./}; echo 1 > cgroup.kill
    while [ -s cgroup.procs ]; do :; done; e=$(( (${EPOCHREALTIME/./}-t)/1000 )); s=$(ps -eo stat=,comm= | grep "Runner\." | grep -v "^Z" | tr -s " " | tr "\n" ",")
    until grep -q "populated 0" cgroup.events; do :; done; w="list empty after $e ms (then: ${s:-none}), all gone after $(( (${EPOCHREALTIME/./}-t)/1000 )) ms"
    cd /home/runner; rm -rf .credentials .credentials_rsaparams .runner _diag _work/_temp; tr -d - < /proc/sys/kernel/random/uuid > /etc/machine-id
    echo "$f, killed $p, $w, alive after: $(ps -eo stat=,comm= | grep "Runner\." | grep -vc "^Z") (dead entries: $(ps -eo stat=,comm= | grep "Runner\." | grep -c "^Z")), agent $(kill -0 $(cat /tmp/dp/agent.pid) 2>/dev/null && echo ALIVE || echo dead)"'); b=$(now)
  [ "$(inside "$m" curl -s http://127.0.0.1:8099)" = "$TOKEN" ] && bg="background program alive" || bg="background program FAILED"
  r=$(vx machine exec --user runner "$m" -- docker exec pg psql -U postgres -Atc "select count(*) from t where id % $N = $((i-1))") || r=FAILED
  echo "$r" > "$TMP/r.$i"; echo "copy $i: ready $((b-a)) ms, done $(( $(now)-a )) ms | $k | $bg | $r rows"
}
pids=(); for i in $(seq "$N"); do copy "$i" > "$TMP/o.$i" 2>&1 & pids+=($!); done
for i in $(seq "$N"); do wait "${pids[$((i-1))]}" || echo "copy $i FAILED" >> "$TMP/o.$i"; done
sleep 5  # keep recording while the copies idle
inside "$(cat "$TMP/m.1")" curl -s -m 2 http://192.0.2.1 || true  # control: the recording must show this attempt, and only this
{ cat "$TMP"/o.*; echo "sum of the shares: $(awk '{s+=$1} END {print s}' "$TMP"/r.*)"; } > "$TMP/result"
cat "$TMP/result"; echo "split took $(( $(now)-t0 - 7000 )) ms in all, about"
sudo pkill -INT -x tcpdump; wait $! 2>/dev/null || true; grep -q "packets captured" "$TMP/err" || echo "NO RECORDING"
sudo tcpdump -Z root -nn -r "$TMP/p" 2>/dev/null > "$TMP/t"
echo "packets sent by the original, while recording: $(grep -E " ($ORIG_TAPS) +In " "$TMP/t" | wc -l)"
echo "packets the copies tried to send, by destination:"; grep -E ' virtax-x\S+ +In ' "$TMP/t" | grep -vE " ($ORIG_TAPS) " | grep -oP '> \K[0-9.]+(?=\.[0-9]+: |: )' | sort | uniq -c | sort -rn | head -8 || true
vx machine exec --input --user runner "$M" -- bash -c 'cat > /tmp/dp/r && mv /tmp/dp/r /tmp/dp/result' < "$TMP/result"
echo "result handed back; waiting for the runner to finish"
for i in $(seq 400); do inside "$M" pgrep "Runner.Listener" >/dev/null 2>&1 || break; sleep 1; done
inside "$M" grep -E 'JobDispatcher|completed with result|Back off|lost|conflict' /tmp/runner.log | grep -iE 'renew|lock|result|back off|lost|conflict|exception' | cut -c1-220 | tail -25 || true
