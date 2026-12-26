#!/bin/bash
# Checks one share of the rows, and what a copy must and must not have.
set -eu
i=$1 n=$2
sql() { docker exec pg psql -U postgres -Atc "$1"; }
[ "started $(sql 'select pg_postmaster_start_time()')" = "$(cat "$RUNNER_TEMP/setup")" ] && echo "same Postgres process"
echo "rows of share $i: $(sql "select count(*) from t where id % $n = $i - 1")"
echo "user $(id -un), folder $PWD, machine $(cut -c1-8 /etc/machine-id)"
pgrep -l '^Runner\.' && { echo "A RUNNER IS ALIVE"; exit 1; } || echo "no runner"
[ -z "${GITHUB_TOKEN:-}${ACTIONS_RUNTIME_TOKEN:-}" ] && echo "no tokens in the environment"
curl -s -m 3 https://api.github.com >/dev/null && { echo "REACHED GITHUB"; exit 1; } || echo "GitHub not reachable"
dp split -- true || [ $? = 3 ] && echo "a copy cannot split"
