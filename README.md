# Dirty Pages

**Set up your CI job once, then fork it while it runs.**

Dirty Pages is a self-hosted GitHub Actions runner on [virtax](https://virtax.dev). A job installs its dependencies,
starts its database and loads its data once. One step then forks the running VM into copies, and each copy runs a
share of the tests with everything already in memory.

> **Status, Dec 26, 2026: it works, and is young.** A push runs a job in a fresh VM, and `dp split` splits it
> ([first splits](bench/results/2026-12-26-first-splits.md)). No benchmark yet, and the install steps have not been tried on an empty server. Progress: [CHECKLIST.md](CHECKLIST.md).

## The problem

To run tests in parallel on GitHub Actions, you start several jobs, and each one repeats the same setup.
Caches save downloads, but they do not save a started database, loaded data or a warm process.

## How it looks

```yaml
jobs:
  test:
    runs-on: dirty-pages
    steps:
      - uses: actions/checkout@v4
      - run: ./setup.sh
      - run: dp split --copies 4 -- ./run-tests.sh --shard {index}/{total}
```

## How it works

1. A job arrives, and a fresh VM is forked for it from a warm template.
2. `dp split` freezes GitHub's runner for a moment and captures the job's VM, memory and disk together, as a virtax point.
3. Each copy starts from that point with outbound traffic off. The duplicated GitHub runner in it wakes frozen and is killed before any test runs.
4. The copies run their share. Their output and exit codes return to the original job. Files come back with `--files`, which is tested but has not run in a live job yet.
5. The copies and the point are removed. If a copy fails, the step fails.

The design, its rules and its risks are in [PLAN.md](PLAN.md).

Copies cannot reach the network at all, so tests that need the internet do not belong in a split.
A copy also holds everything the job's memory holds. Treat it as knowing every secret the job knows.

## Layout

| Folder | Holds |
|---|---|
| `cmd/listener` | Go program that receives jobs from GitHub |
| `cmd/dp` | Go binary inside the job VM: `dp split` and its agent |
| `internal` | Go code the two share |
| `controller` | TypeScript service that creates, splits and removes VMs |
| `images/runner` | Image for the job VM |
| `examples` | A workflow that loads a database once and splits |
| `bench` | Benchmark, with raw results in `bench/results` |
| `scripts` | Install and cleanup helpers |
| `infra` | Terraform for the server |
| `cluster` | virtax cluster file. Its keys stay out of git |
| `docs` | Notes too long for this page |

## Run it

You need a Linux server with KVM and kernel 6.17 or later, a GitHub repository, and about half an hour.
In short: install virtax, build the job VM's template, make a GitHub App, install the controller.
Every command is in [docs/install.md](docs/install.md). Then try the [example](examples/postgres).

Without a server, the tests run on any machine with Go 1.27 and Node 22.18. They use the fake cluster in virtax's SDK:

```bash
go test -race ./...
cd controller && npm ci && npm test
```

## What is new

virtax can capture a running VM and start copies of it. Dirty Pages makes that safe and useful for a CI job in progress:

- **A job splits itself with one command**, inside an ordinary GitHub Actions workflow.
- **The copies do not act as the job.** Each wakes with a duplicate of GitHub's runner and its credentials. That runner is
  frozen before the capture and killed before any test. The copy has its own network with outbound traffic off.
- **A crash leaves nothing behind.** The controller's only record is labels on the VMs. After `kill -9`, the next one takes up
  running jobs and removes the rest. We did this [during live splits](bench/results/2026-12-26-first-splits.md).

Forking a CI machine is not new in itself: see [earlier work](#earlier-work).

## Results

No benchmark yet. Early measurements are in `bench/results`. Numbers will appear here only with the raw data behind them in `bench/results`.

## What was made during the hackathon

Everything in this repository. Work began on Dec 24, 2026. It builds on virtax, GitHub's
[`actions/scaleset`](https://github.com/actions/scaleset) client and GitHub's runner. AI tools are used for research and code.

## Earlier work

Forking a running CI machine is not a new idea. See [IDEAS.md](IDEAS.md) for the earlier work we know of.

## License

Copyright 2026 ChetanThapliyal. Licensed under the [Apache License 2.0](LICENSE).

The programs are built with packages that keep their own licenses. We include none of their source here.

| Part | Uses |
|---|---|
| `cmd/listener` | `actions/scaleset` and `golang-jwt/jwt` (MIT), `google/uuid` (BSD 3-clause) |
| `controller` | `virtax` SDK (Apache 2.0), and the packages it brings: MIT, ISC, BSD 3-clause or Apache 2.0 |
