# Dirty Pages: build plan

Team and project name: **Dirty Pages**. Updated Dec 26, 2026.
Deadline: Jan 2 23:59 CET = Jan 3 04:29 IST. Our own cutoff: Jan 2 22:00 IST. About 3 hours per evening.

Tasks by phase: [CHECKLIST.md](CHECKLIST.md). Why this idea and not another: [IDEAS.md](IDEAS.md). Rules: [virtax.dev/hackathon](https://virtax.dev/hackathon/).

## What we are building

A self-hosted GitHub Actions runner on virtax where **a running job can split itself**.

The job installs, starts its database and loads its data once. One step then forks the live VM into N copies.
Each copy runs a share of the tests with everything already in memory, and the results return to the one job.

```yaml
runs-on: dirty-pages
steps:
  - uses: actions/checkout@v4
  - run: ./setup.sh            # install, start Postgres, load data: once
  - run: dp split --copies 4 -- ./run-tests.sh --shard {index}/{total}
```

This syntax is a proposal. Nothing is built yet.

## Decision and gates

CI splitting is the choice. Both gates passed on Dec 26.

| Gate | Passes when | If it fails |
|---|---|---|
| **A. Dec 24: virtax runs** | A fork answers on the server, and we have its time. **Passed Dec 26**: about 0.6 s ([numbers](bench/results/2026-12-26-fork-timing.md)) | Develop on GitHub-hosted runners (free for public repos); rent a GCP n2-standard-4 for long sessions |
| **B. Dec 25: a split works by hand** | All five checks below pass. **Passed Dec 26** | Same evening, choose: plain warm runners with failed-job debugging, or Kubernetes pods |

Gate B checks, on a VM that is running a real GitHub job:

1. Capture it mid-job. The original job still finishes green.
2. A copy started with outbound traffic off sends **no** packet outside, from its first moment. Check with a packet capture on the host.
3. In the copy, the runner can be killed and a command run through `exec`.
4. Postgres, started before the capture, answers in the copy with its data.
5. Four copies fit in memory beside the original.

**All five passed on Dec 26**, with two real GitHub jobs split into four ([numbers](bench/results/2026-12-26-gate-b.md)).
Kubernetes is no longer an option.

## Design

```
GitHub <--long poll-- listener (Go) --JSON lines--> controller (TypeScript, virtax SDK)
                                                       |
                         template point --fork-->  job VM: runner + dp agent
                                                       |  dp split
                                                       v
                                         capture --> copy 1 .. copy N --> results back to the job
```

| Part | Job | Why this way |
|---|---|---|
| `cmd/listener` | Talks to GitHub through its `actions/scaleset` client | The official client is Go. It long-polls, so we open no inbound port |
| `controller` | Owns every VM, disk, network and point | virtax has no Go SDK, and the TypeScript SDK has a fake control plane for tests |
| `cmd/dp` | Runs in the job VM: the `dp split` command and a small agent | One static binary, so any image can use it |
| `images/runner` | The job VM: GitHub's runner image plus our setup, captured as a template | No image to publish, so anyone can rebuild it |

**The agent uses no network and no key.** The controller starts it with `exec` and speaks to it over that stream.
`dp split` reaches the agent on a local socket. A job never holds a virtax credential.

### What a split does

1. `dp split` sends the command, folder and copy count to the controller, then waits.
2. The controller moves the waiting step, its parents up to `run.sh`, and our own agent into one cgroup and freezes it.
   Every copy then wakes with a
   runner that cannot run, while the job's own background programs carry on. It captures a
   point, waits until the instant has been taken, then thaws, always from outside the VM. `capture` returns earlier; the first copy of the point's disk that virtax accepts shows it. The copies need not wait for the point to be **ready**, which takes seconds longer ([numbers](bench/results/2026-12-26-early-fork.md)).
3. For each copy: copy the disks, make a private network, start the VM with outbound traffic off.
4. In each copy: kill the frozen runner and the agent, check they are gone, renew `/etc/machine-id`.
5. Run the command with a cleaned environment, as the job's own user.
6. Stream output back with a copy number on each line. Collect exit codes and named result files.
7. Remove the copies, their networks and the point. The step fails if any copy failed.

### Rules the code must keep

- A copy never contacts GitHub. Outbound traffic stays off until the runner is confirmed dead, and opens only if asked.
- A copy never shares the original's network. Outbound rules do not cover machines on the same network.
- Other programs in a copy run for a moment before it has its own name and address. Only the frozen ones wait.
- Every copy ends in exactly one result: passed, failed, timed out or lost. A lost copy fails the step.
- Everything we create carries our label and the job's id. After `kill -9` of the controller, a restart leaves no orphans.
- A cancelled job removes its copies too.
- Points hold whatever was in memory, secrets included. Remove them after the split. Keeping a failed copy is opt-in and expires.

## Schedule

| Day | Work | Done when |
|---|---|---|
| Thu Dec 24 | Registered and joined Discord (done). Pick a [server](docs/servers.md), virtax install, template quickstart | **Gate A**, passed Dec 26 |
| Fri Dec 25 | By hand: runner image, GitHub App, one real job in a fork, then the split checks. Time each stage | **Gate B** |
| Sat Dec 26 | Listener and controller: job arrives, fork, run, discard | A push runs a job with no manual step |
| Sun Dec 27 | Concurrency limit, timeouts, cancel, orphan cleanup, tests on the fake. Public repo | `kill -9` leaks nothing. **Submit v0** with a rough video |
| Mon Dec 28 | `dp` agent and `dp split`: capture, copies, run, exit codes | A real workflow splits into 4 and goes green |
| Tue Dec 29 | Split safety: runner kill, clean environment, result files, cancel, lost copy | Every rule above has a test |
| Wed Dec 30 | Keep a failed copy and open a shell in it. Template rebuild by command | Shell opened in the failed test's exact state |
| Thu Dec 31 | Benchmark from one command, results stored with raw data | Results table is generated, not typed |
| Fri Jan 1 | Feature freeze. README. Clean install using only the README | Works on an empty server |
| Sat Jan 2 | Final benchmark, video under 3 minutes, submit by 22:00 IST | Submitted, links checked logged out |

**If late, cut in this order:** automatic template rebuild, shell in a failed copy, result file collection.
**Never cut:** runner kill and network block, orphan cleanup, benchmark, clean install test.
**Dropped from the first plan:** standby pool, metrics endpoint.

## Who does what

| You | Claude |
|---|---|
| Registration, Discord, star | Code, tests, docs |
| Google project and credits | Server in `infra/`, virtax install in `cluster/` |
| GitHub App: create it, keep the key on the server | Listener setup that reads the key there |
| Record the video, press submit | Video script, benchmark, submission checklist |

Free agents (agy, opencode) take lookups and summaries. Their reports are checked before use.

## Benchmark

Three ways to run the same tests on the same machine:

1. One job, no split.
2. N separate jobs, each doing its own setup. This is what a GitHub matrix does.
3. One job, split into N.

Use two workloads: one with heavy setup, where we expect to gain, and one limited by CPU, where we expect little on
a small server. Publish both. Give the median, slowest and number of runs, with hardware and virtax build.

Keep these times apart: **fork** (request to VM answering), **split** (`dp split` to first test running), and
**job start** (queued to first step, which includes GitHub's delay). Quote none before we measure it.

## Risks

| Risk | What we know | Answer |
|---|---|---|
| First capture is slow | Measured: ready time follows memory changed since the last capture, about 160 MB/s on this disk (2 GB: 14 s, 256 MB: 1.8 s, little: 0.15 s) | Start job VMs from a template point, so a split writes only what the job changed. Try a faster disk before the benchmark |
| Copied runner reaches GitHub | Tested: 0 packets left in 5 of 5 blocked copies. A frozen runner did not even try | Freeze, block, separate network, kill |
| Docker inside a VM | Works. Needs iptables, cgroups mounted by the VM's main process (each `exec` has private mounts), and `/run/user/0` | Built into `images/runner` |
| Copies compete for processors | Four 2 vCPU copies fill a 4 vCPU server, and first use of memory is slow in a fresh copy | n2-standard-8 for the benchmark. Say plainly that very short tests do not gain |
| Runner loses its job during a freeze | Tested: an 85 s freeze did no harm. Each renewal is good for 10 minutes | Give up on a split that would freeze it for more than 5 minutes |
| Memory: 16 GB (n2-standard-4) | Default overcommit is 2x, and each VM needs its full size free when placed. A copy has the original's size | 2 GB job VMs, at most 4 copies |
| Slow assignment after a listener restart | An open report describes waits of minutes ([scaleset 156](https://github.com/actions/scaleset/issues/156)) | Test it. Creating a fresh scale set helped in one of the reporter's two runs |
| Scale sets on a personal-account repo | Not confirmed in GitHub's docs | Try Dec 25. If refused, use a free organization |
| Disks made at the same moment | virtax [issue 1944](https://github.com/boxd-sh/virtax/issues/1944) concerns disks from new images | Build one template at a time |
| Capture chains stop at 63 | virtax [issue 1935](https://github.com/boxd-sh/virtax/issues/1935) | Rebuild templates from the image, never capture on a capture |

## Install notes

- Server: Google n2-standard-4, made by `infra/`. Installed Dec 26 with virtax 0.1.21 from `cluster/cluster.toml` (from `cluster.toml.example`), in under 2 minutes. The pool file takes 64 GiB.
- The installer needs the SSH key in an agent: `ssh-agent sh -c 'ssh-add ~/.ssh/homelab && ./virtax-install up cluster.toml'`, run in `cluster/`.
- `vx` is on the server: `. ~/.config/dp/env`, then `vx node list`. Port 7400 is closed to the internet.
- Hibernate or stop VMs before stopping the server, or they end as in a power cut.
- Check first: `uname -r` is 6.17 or later, `/dev/kvm` exists, `sudo -n true` works.
- Then follow the [one-server guide](https://docs.virtax.dev/setup/install/one-server.md) and the [template guide](https://docs.virtax.dev/build/templates.md).
- If VMs reach nothing outside, look at `net.ipv4.conf.all.rp_filter` (`infra/` sets it to 2) and at ufw or Docker rules on the host.
- Keep the SDK, `vx` and the cluster on the same release.
- `.virtax-state/` holds the operator key. It stays out of git, as does the GitHub App key.
