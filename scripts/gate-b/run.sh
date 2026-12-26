#!/usr/bin/env bash
# Runs on your computer: ./run.sh OWNER/REPO user@server [copies] [extra freeze seconds] [seconds to work after]
set -euo pipefail
REPO=$1 HOST=$2 N=${3:-4} EXTRA=${4:-0} AFTER=${5:-5} L=dp-$(date +%s)-$RANDOM
SSH=(ssh -i "${KEY:-$HOME/.ssh/homelab}" -o IdentitiesOnly=yes -o BatchMode=yes "$HOST")
"${SSH[@]}" "cat > ~/gate-b-server.sh" < "$(dirname "$0")/server.sh"
JIT=$(gh api -X POST "repos/$REPO/actions/runners/generate-jitconfig" -f name="$L" -F runner_group_id=1 -f "labels[]=$L" --jq .encoded_jit_config)
gh workflow run split-by-hand.yml -R "$REPO" -f label="$L" -f after="$AFTER" >/dev/null
printf '%s\n' "$JIT" | "${SSH[@]}" ". ~/.config/dp/env; PATH=~/.local/bin:\$PATH; export TEMPLATE=${TEMPLATE:-}; bash ~/gate-b-server.sh $N $EXTRA" || echo "server script failed"
ID=$(gh run list -R "$REPO" -w split-by-hand.yml -L 10 --json databaseId,createdAt --jq '.[0].databaseId'); [ -z "${RUN_FILE:-}" ] || echo "$ID" > "$RUN_FILE"
for i in $(seq 24); do [ "$(gh run view "$ID" -R "$REPO" --json status --jq .status)" = completed ] && break; sleep 5; done
gh run view "$ID" -R "$REPO" --json status,conclusion,jobs --jq '"GitHub says: \(.status) \(.conclusion)", (.jobs[] | "runner \(.runnerName // "?")", (.steps[] | "  \(.conclusion)  \(.name)"))'
echo "runners still registered: $(gh api "repos/$REPO/actions/runners" --jq .total_count)"
