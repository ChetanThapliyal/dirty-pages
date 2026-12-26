#!/usr/bin/env bash
# Times virtax forks. Run on the server, with VIRTAX_API and VIRTAX_API_KEY set.
#   [MB=256] [MEMORY=2G] ./time-fork.sh [single forks] [parallel forks]   (MB: memory the program fills)
# Everything it makes is named ft-* and removed at the end.
set -euo pipefail
RUNS=${1:-5} PAR=${2:-4} MB=${MB:-256} MEMORY=${MEMORY:-2G} IMAGE=${IMAGE:-docker.io/library/python:3.12-slim}
TAG=ft-$$ MACHINES=() POINTS=() NET= BOOT=
now() { echo $((${EPOCHREALTIME/./} / 1000)); }
id() { jq -r .id; }
cleanup() {
  set +e
  for m in "${MACHINES[@]}" $(cat "$TMP"/m.* 2>/dev/null); do
    { vx machine stop "$m" --force --wait || vx machine stop "$m" --wait; vx machine remove "$m" --disks all; } >/dev/null 2>&1 &
  done; wait
  for p in "${POINTS[@]}"; do vx point remove "$p" >/dev/null 2>&1; done
  [ -n "$NET" ] && vx network remove "$NET" >/dev/null 2>&1
  rm -r "$TMP"
}
TMP=$(mktemp -d); trap cleanup EXIT

# The program: a token made once at start, and MB megabytes of memory really in use.
PROG='
import http.server,os,socket,time
token=os.urandom(8).hex(); start=time.monotonic(); ballast=[]
def fill(mb):
  for _ in range(mb): ballast.append(os.urandom(1<<20))
fill(int(os.environ["MB"]))
class H(http.server.BaseHTTPRequestHandler):
  def do_GET(s):
    if s.path!="/": fill(int(s.path[1:]))
    s.send_response(200); s.end_headers()
    s.wfile.write(f"{token} pid={os.getpid()} up={time.monotonic()-start:.1f}s mem={len(ballast)}MB host={socket.gethostname()}".encode())
  def log_message(s,*a): pass
http.server.HTTPServer(("0.0.0.0",8080),H).serve_forever()'
ASK='import urllib.request as u;print(u.urlopen("http://127.0.0.1:8080/",timeout=5).read().decode())'
ask() { vx machine exec "$1" -- python -c "$ASK"; }
fill() { vx machine exec "$1" -- python -c "import urllib.request as u;u.urlopen('http://127.0.0.1:8080/$2').read()"; }
written() { awk '$3 ~ /^(sda|nvme0n1)$/ {print int($10/2048)}' /proc/diskstats; }  # MB written to the server's disk
# capture MACHINE LABEL: sets POINT
capture() {
  local t0 t1 t2 w; w=$(written); t0=$(now)
  POINT=$(vx machine capture "$1" --name "$TAG-p${#POINTS[@]}" --json | id); POINTS+=("$POINT")
  t1=$(now); vx point wait "$POINT" >/dev/null; t2=$(now)
  printf 'capture: %-34s ready %6d ms, %5d MB written\n' "$2" $((t2-t0)) $(( $(written)-w ))
}
until_answer() { local i; for i in $(seq 1 300); do ask "$1" 2>/dev/null && return; sleep 0.05; done; echo "no answer from $1" >&2; return 1; }

# fork NAME: prints "disk_ms create_ms answer_ms total_ms | answer"
fork() {
  local t0 t1 t2 t3 d m a
  t0=$(now); d=$(vx disk copy "$PDISK" --name "$1-boot" --json | id); vx disk wait "$d" >/dev/null
  t1=$(now); m=$(vx machine create "$d" --point "$POINT" --name "$1" --net "eth0=$NET" --wait --json | id); echo "$m" > "$TMP/m.$1"
  t2=$(now); a=$(until_answer "$m"); t3=$(now)
  printf '%5d %6d %6d %6d | %s\n' $((t1-t0)) $((t2-t1)) $((t3-t2)) $((t3-t0)) "$a"
}

NET=$(vx network create --name "$TAG" --json | id)
t0=$(now); BOOT=$(vx disk from-image "$IMAGE" --name "$TAG-boot" --json | id); vx disk wait "$BOOT" >/dev/null
echo "image to disk      $(( $(now)-t0 )) ms"
t0=$(now); M=$(vx machine create "$BOOT" --name "$TAG-src" --cpus 2 --memory "$MEMORY" --net "eth0=$NET" --wait --json -- env MB="$MB" python -c "$PROG" | id); MACHINES+=("$M")
t1=$(now); SRC=$(until_answer "$M"); echo "cold start         running $((t1-t0)) ms, first answer $(( $(now)-t0 )) ms"
echo "source             $SRC"
t0=$(now); vx machine exec "$M" -- true; t1=$(now); ask "$M" >/dev/null
echo "check overhead     exec alone $((t1-t0)) ms, exec + python check $(( $(now)-t1 )) ms (on a warm machine)"

capture "$M" "first, ${MB} MB in use"
capture "$M" "again, little changed"
fill "$M" 256; capture "$M" "again, 256 MB more filled"
PDISK=$(vx point get "$POINT" --json | jq -r '.disks[] | select(.name=="boot") | .disk')

echo; echo " disk create answer  total | answer (ms)"
for i in $(seq "$RUNS"); do
  fork "$TAG-f$i"; m=$(cat "$TMP/m.$TAG-f$i"); vx machine stop "$m" --force --wait >/dev/null
  vx machine remove "$m" --disks all >/dev/null; rm "$TMP/m.$TAG-f$i"
done
echo; echo "$PAR at once:"
t0=$(now); pids=(); for i in $(seq "$PAR"); do fork "$TAG-q$i" & pids+=($!); done
for p in "${pids[@]}"; do wait "$p"; done; echo "all $PAR answered in $(( $(now)-t0 )) ms"
m=$(cat "$TMP/m.$TAG-q1"); capture "$m" "of a fork, little changed"
fill "$m" 256; capture "$m" "of a fork, 256 MB more filled"
echo "source afterwards  $(ask "$M")"
