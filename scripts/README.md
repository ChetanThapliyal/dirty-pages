# scripts

| Script | Does |
|---|---|
| `build-template.sh` | On the server: builds the job VM's template |
| `install-controller.sh` | From here: puts the controller and the listener on the server, or updates them. Running jobs go on |
| `controller.service` | The systemd unit it installs |
| `time-fork.sh`, `check-copy-network.sh`, `split-by-hand.sh`, `gate-b/` | The measurements and checks behind `bench/results` |
