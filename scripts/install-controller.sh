#!/usr/bin/env bash
# Puts the controller and the listener on the server and starts them. Run it here; run it again to update.
#   ./scripts/install-controller.sh user@server [ssh options]
# Settings come from ~/.config/dirty-pages: controller.env (see docs/protocol.md) and github-app.pem, the GitHub App's key.
# Jobs that run go on during an update: the new controller takes them up.
set -euo pipefail
cd "$(dirname "$0")/.."
SERVER=${1:?usage: install-controller.sh user@server [ssh options]}; shift
CONF=${DP_CONF:-$HOME/.config/dirty-pages}
run() { ssh -o BatchMode=yes "${SSH[@]}" "$SERVER" "$@"; }
SSH=("$@")

CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags=-s -o bin/listener ./cmd/listener
# Compiled here, because Ubuntu's Node is built without support for TypeScript.
rm -rf controller/dist
(cd controller && npm run --silent build)
tar -cz controller/{package.json,package-lock.json,dist} scripts/controller.service bin/listener |
  run 'mkdir -p ~/dirty-pages/new && tar -xz -C ~/dirty-pages/new && cd ~/dirty-pages/new/controller && npm ci --omit=dev --no-audit --no-fund --silent'
# The secrets go through standard input, never through a command line.
run 'umask 077; cat > ~/.config/dp/github-app.pem' < "$CONF/github-app.pem"
run 'umask 077; { cat; echo "DP_LISTENER=$HOME/dirty-pages/bin/listener"; echo "DP_APP_KEY_FILE=$HOME/.config/dp/github-app.pem"; sed "s/^export //" ~/.config/dp/env; } > ~/.config/dp/controller.env' < "$CONF/controller.env"
run 'set -e; cd ~/dirty-pages
  sudo systemctl stop dp-controller 2>/dev/null || true
  rm -rf controller bin; mv new/controller new/bin .; cp new/scripts/controller.service scripts/; rm -rf new
  sudo install -m 644 scripts/controller.service /etc/systemd/system/dp-controller.service
  sudo systemctl daemon-reload; sudo systemctl enable --now dp-controller
  sleep 5; systemctl is-active dp-controller; journalctl -u dp-controller -n 15 --no-pager -o cat'
