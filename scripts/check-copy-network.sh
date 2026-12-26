#!/usr/bin/env bash
# Does a copied VM send anything outside when it starts with outbound traffic off?
# Run on the server, with VIRTAX_API and VIRTAX_API_KEY set: ./check-copy-network.sh MACHINE [rounds]
#
# A stand-in for the runner sends a UDP packet every ms, and opens TCP connections, to 192.0.2.1 (reserved, owned by
# nobody). The VM is captured while that runs, then the original's sender is stopped, so every packet recorded
# afterwards comes from a copy. "tried" counts packets at the copy's own network card, "left" those on the server's.
# Open copies are the control: they must show packets leaving.
set -euo pipefail
M=$1 ROUNDS=${2:-5} CARD=$(ip route get 1.1.1.1 | grep -oP 'dev \K\S+') TAG=cn-$$
TMP=$(mktemp -d) POINTS=() NETS=() MS=()
gone() { vx machine stop "$1" --force --wait >/dev/null 2>&1; vx machine remove "$1" --disks all >/dev/null 2>&1; }
cleanup() {
  set +e; for m in "${MS[@]}"; do gone "$m"; done
  for p in "${POINTS[@]}"; do vx point remove "$p" >/dev/null 2>&1; done
  for n in "${NETS[@]}"; do vx network remove "$n" >/dev/null 2>&1; done
  rm -r "$TMP"
}
trap cleanup EXIT
SENDER='
import socket,time
u=socket.socket(socket.AF_INET,socket.SOCK_DGRAM); n=0; old=[]
while True:
  n+=1
  try: u.sendto(b"x",("192.0.2.1",9))
  except OSError: pass
  if n%50==0:
    t=socket.socket(); t.setblocking(False); t.connect_ex(("192.0.2.1",443)); old.append(t)
    if len(old)>20: old.pop(0).close()
  time.sleep(0.001)'
start_sender() { vx machine exec "$M" -- bash -c 'mkdir -p /sys/fs/cgroup/fake-runner; echo $$ > /sys/fs/cgroup/fake-runner/cgroup.procs; setsid python3 -c "$1" >/dev/null 2>&1 </dev/null &' _ "$SENDER"; sleep 1; }
stop_sender() { vx machine exec "$M" -- bash -c 'echo 1 > /sys/fs/cgroup/fake-runner/cgroup.kill; echo 0 > /sys/fs/cgroup/fake-runner/cgroup.freeze'; sleep 0.5; }
freeze() { vx machine exec "$M" -- bash -c 'cd /sys/fs/cgroup/fake-runner; echo 1 > cgroup.freeze; until grep -q "frozen 1" cgroup.events; do :; done'; }
capture() { POINT=$(vx machine capture "$M" --name "$TAG" --json | jq -r .id); POINTS+=("$POINT"); vx point wait "$POINT" >/dev/null 2>&1
  PDISK=$(vx point get "$POINT" --json | jq -r '.disks[]|select(.name=="boot")|.disk'); }
# copy LABEL EGRESS: starts one copy on a network of its own, records 3 s of packets; leaves it in $C
copy() {
  local net d; net=$(vx network create --name "$TAG" --json | jq -r .id); NETS+=("$net")
  d=$(vx disk copy "$PDISK" --name "$TAG" --json | jq -r .id); vx disk wait "$d" >/dev/null 2>&1
  sudo tcpdump -Z root -i any -nn -U -w "$TMP/p" 'host 192.0.2.1' 2>"$TMP/err" & sleep 1
  C=$(vx machine create "$d" --point "$POINT" --name "$TAG" --net "eth0=$net" --egress "eth0=$2" --wait --json 2>/dev/null | jq -r .id); MS+=("$C")
  sleep 3; sudo pkill -INT -x tcpdump; wait $! 2>/dev/null || true
  sudo tcpdump -Z root -nn -r "$TMP/p" 2>/dev/null > "$TMP/t"; grep -q "packets captured" "$TMP/err" || { echo "no recording: $(cat "$TMP/err")" >&2; exit 1; }; cp "$TMP/t" /tmp/last-capture.txt
  printf '%-34s %-11s tried %5d   left %5d\n' "$1" "$(vx machine exec "$C" -- hostname -I | awk '{print $1}')" \
    "$(grep -cE ' virtax-x\S+ +In ' "$TMP/t" || true)" "$(grep -cE " $CARD +Out " "$TMP/t" || true)"
}
vx machine exec "$M" -- mountpoint -q /sys/fs/cgroup || { echo "the VM has no /sys/fs/cgroup mounted by its main process" >&2; exit 1; }
start_sender; capture; stop_sender
echo "sender running when captured:"
for i in $(seq "$ROUNDS"); do copy "open $i" all; gone "$C"; copy "blocked $i" none; [ "$i" = "$ROUNDS" ] || gone "$C"; done
echo; echo "from inside the last blocked copy:"
SRCIP=$(vx machine exec "$M" -- hostname -I | awk '{print $1}')
try() { printf '  %-34s ' "$1"; shift; if vx machine exec "$C" -- timeout 4 "$@" >/dev/null 2>&1; then echo reached; else echo "not reached"; fi; }
try "https://api.github.com" curl -s https://api.github.com
try "1.1.1.1 by address" curl -s http://1.1.1.1
try "name lookup of github.com" getent hosts github.com
try "the original VM ($SRCIP:5432)" bash -c "echo > /dev/tcp/$SRCIP/5432"
try "the server's virtax API" bash -c "echo > /dev/tcp/10.10.0.10/7400"
try "Google's metadata server" curl -s http://169.254.169.254/
echo "  then opened:"; vx machine egress "$C" eth0 --all >/dev/null; sleep 1; try "https://api.github.com" curl -s https://api.github.com
vx machine egress "$C" eth0 --none >/dev/null; sleep 1; echo "  then closed again:"; try "https://api.github.com" curl -s https://api.github.com
gone "$C"
start_sender; freeze; capture; stop_sender
echo; echo "sender frozen when captured:"
copy "open, frozen" all
vx machine exec "$C" -- bash -c 'cd /sys/fs/cgroup/fake-runner; echo "  in the copy: $(wc -l < cgroup.procs) frozen process(es)"; echo 1 > cgroup.kill; sleep 0.3; echo "  after the kill: $(wc -l < cgroup.procs)"'
