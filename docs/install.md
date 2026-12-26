# Install on one server

These are the steps used on our own server, Ubuntu 26.04 on Google Cloud. **They have not yet been repeated on an empty server.**

| Where | Needs |
|---|---|
| Server | x86-64, kernel 6.17 or later, `/dev/kvm`, 16 GB of memory for four copies, 100 GB of disk, a user named `ubuntu` with passwordless `sudo` |
| Your computer | Linux, Go 1.27, Node 22.18 or later, `ssh` with a key for the server in your agent (`ssh-add`) |

[infra](../infra/README.md) makes such a server on Google Cloud. [servers.md](servers.md) lists others.
Below, `SERVER` is what you give to `ssh`, for example `ubuntu@203.0.113.10`. Run everything from the root of this repository.

```bash
export SERVER=ubuntu@203.0.113.10
```

## 1. virtax

Follow [virtax's guide for one server](https://docs.virtax.dev/setup/install/one-server.md) in the folder `cluster`, starting
from our cluster file. In it, set `ssh`, `at`, `blocks`, `addresses` and `outside` for your server.

```bash
cd cluster
cp cluster.toml.example cluster.toml     # then edit it
curl -fsSL https://storage.googleapis.com/virtax-releases/install-virtax-install.sh | sh
./virtax-install up cluster.toml --dry-run
./virtax-install up cluster.toml
cd ..
```

`cluster/.virtax-state` now holds the cluster's keys. It is not in git. Keep it.

On Google Cloud, VMs reach nothing outside until `net.ipv4.conf.all.rp_filter` is 2. `infra` sets it.

## 2. Tools and access on the server

```bash
ssh $SERVER 'sudo apt-get update -q && sudo apt-get install -y -q nodejs npm jq
  mkdir -p ~/.local/bin ~/.config/dp ~/dirty-pages && chmod 700 ~/.config/dp
  curl -fsSL https://github.com/boxd-sh/virtax/releases/download/v0.1.21/vx-linux-x86_64.tar.gz | tar -xz -C ~/.local/bin vx'
```

The controller needs the cluster's address and key. Use the address you set as `at`. The key goes through standard input:

```bash
ssh $SERVER 'umask 077; { echo "export VIRTAX_API=10.10.0.10"; printf "export VIRTAX_API_KEY=%s\n" "$(cat)"; } > ~/.config/dp/env' \
  < cluster/.virtax-state/api-key
ssh $SERVER '. ~/.config/dp/env; ~/.local/bin/vx node list'
```

Node must be 22.18 or later on the server too: `ssh $SERVER node --version`.

## 3. The job VM's template

```bash
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags=-s -o bin/dp ./cmd/dp
tar -cz scripts/build-template.sh images/runner bin/dp | ssh $SERVER 'tar -xz -C ~/dirty-pages'
ssh $SERVER '. ~/.config/dp/env; PATH=~/.local/bin:$PATH ~/dirty-pages/scripts/build-template.sh'
```

It takes about two minutes and prints the template's id. Add tools your jobs need to `images/runner/provision` first.
Jobs use the newest template.

## 4. GitHub App

1. On GitHub: Settings, Developer settings, GitHub Apps, New GitHub App. Turn the webhook off.
2. Under repository permissions, set **Administration** to read and write. Nothing else is needed.
3. Create it, then generate a private key. Install the App on the one repository that will use the runner.
4. Note the App's client ID, and the installation's number: the last part of the address of its settings page.

Use a private repository. On a public one, a pull request from a stranger could run code on your server.

```bash
mkdir -p -m 700 ~/.config/dirty-pages
mv ~/Downloads/YOUR-APP.*.private-key.pem ~/.config/dirty-pages/github-app.pem
cat > ~/.config/dirty-pages/controller.env <<'END'
DP_GITHUB_URL=https://github.com/OWNER/REPO
DP_APP_CLIENT_ID=
DP_APP_INSTALLATION_ID=
DP_SCALE_SET=dirty-pages
DP_MAX_JOBS=2
END
chmod 600 ~/.config/dirty-pages/*
```

Fill in the first three. All settings are listed in the [controller's README](../controller/README.md).

## 5. Controller

```bash
(cd controller && npm ci)
./scripts/install-controller.sh $SERVER
```

The log it prints should end with `listener.ready`. Run the same command again to update. Running jobs go on.

## 6. Try it

Add the [example](../examples) to your repository and push. Watch the controller with:

```bash
ssh $SERVER journalctl -u dp-controller -f -o cat
```

## Remove it

```bash
ssh $SERVER 'sudo systemctl disable --now dp-controller; cd ~/dirty-pages/controller && set -a && . ~/.config/dp/controller.env && node dist/main.js clean'
```

This stops the service and removes every VM, copy, network and point of ours except templates.
