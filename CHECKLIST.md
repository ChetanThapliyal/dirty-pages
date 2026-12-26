# Checklist

What is left to do, phase by phase. Design and reasons are in [PLAN.md](PLAN.md). Updated Dec 26, 2026.
**Own cutoff: Sat Jan 2, 22:00 IST.** Tasks marked **You** need the account owner. A phase ends only when its last line is true.

## Phase 0. Setup: done

- [x] Register the team, join Discord
- [x] Server from Terraform (`infra/`), virtax 0.1.21 (`cluster/`)
- [x] Gate A: a fork answers, about 0.6 s ([numbers](bench/results/2026-12-26-fork-timing.md))

## Phase 1. Gate B: done Sat Dec 26

- [x] Docker works in the VM: Postgres, an image build, a container with internet
- [x] A blocked copy sends nothing outside, from its first moment (5 of 5; open copies leak every time)
- [x] The runner's stand-in is frozen before the capture and killed in the copy
- [x] Postgres answers in every copy, same process, right data
- [x] Four copies fit beside the original ([numbers](bench/results/2026-12-26-gate-b.md))
- [x] **You:** agree to a private test repository
- [x] Two real GitHub jobs, each split into 4 mid-job, ended green
- [x] No copy tried to contact GitHub, and the runner kept its job through an 85 s freeze
- [x] **Gate B passed: we build the CI split**

## Phase 2. A push runs a job: Sat Dec 26 to Sun Dec 27

- [x] `git init`, first commit
- [x] Public repository
- [x] **You:** GitHub App with repository Administration read and write, installed on one repository. Key stays on the server
- [x] A scale set registers on a personal-account repository. No organization needed
- [x] Write down the messages listener, controller and `dp` exchange ([docs/protocol.md](docs/protocol.md))
- [x] `images/runner`: GitHub's pinned runner image plus our setup. Not published, so no registry is needed
- [x] Template with one command (`scripts/build-template.sh`, about 1.5 minutes). A job VM forked from it has Docker answering in about 1 s
- [x] Listener (Go): scale set, long poll, one JSON line per event, tests
- [x] Controller (TypeScript): fork from the template, start the job, remove the VM. Tests on virtax's fake
- [x] Concurrency limit, cancel, orphan cleanup, live. The time limit for a job is tested on the fake only
- [x] **A push runs a job with no manual step, and `kill -9` of the controller leaks nothing** ([log](bench/results/2026-12-26-first-jobs.md))
- [ ] **You:** submit v0 on Dec 27 with a rough video. The last submission counts

## Phase 3. `dp split`: Mon Dec 28

- [x] `dp` agent in the VM, reached over `exec`. `dp split` finds it on a local socket
- [x] Freeze only the runner and the waiting step, not what the job left running in the background. Capture, wait until the instant is taken, thaw
- [x] Copies: own network, outbound off, runner killed, new `/etc/machine-id`
- [x] Run the command as the job's user. Output with a copy number, exit codes back
- [x] Remove copies, networks and the point, also after a failure
- [x] **A real workflow splits into 4 and goes green** ([log](bench/results/2026-12-26-first-splits.md))

## Phase 4. Split safety: Tue Dec 29

- [x] Clean the copy: runner credentials, `_work/_temp`, tokens in the environment
- [x] Every copy ends as passed, failed, timed out or lost. A lost copy fails the step
- [ ] Cancelled job and killed copy are tested, live too. Still open: a server without memory for the copies
- [ ] The packet check runs from one command. Done once against the real product: nothing left the copies
- [ ] Result files copied back
- [ ] **Every rule in PLAN.md has a test**

## Phase 5. Debugging and templates: Wed Dec 30

- [ ] Keep a failed copy on request, open a shell in it, let it expire
- [ ] Example project in `examples` whose setup is truly slow
- [ ] **Shell opened in a failed test's exact state**

## Phase 6. Benchmark: Thu Dec 31

- [ ] Move to n2-standard-8: four copies fill the processors of the 4 vCPU server
- [ ] Three ways: one job, N separate jobs, one job split. Two workloads, one of which should not gain
- [ ] Five runs each: median and slowest, with raw data
- [x] Shorter wait for the copies: they start before the point is ready, so capturing in the background is not needed
- [ ] Try a faster disk for the capture. **You:** agree to its cost first
- [ ] **One command produces the results table**

## Phase 7. Make it usable by a judge: Fri Jan 1

- [ ] Feature freeze
- [ ] README: final pass. What it does, how to run it, what is new, limits and earlier work are there since Dec 26
- [x] License file (Apache 2.0), and licenses of what we use
- [ ] Search the whole repository and its history for keys and personal details
- [ ] **A clean install works using only the README**

## Phase 8. Submit: Sat Jan 2

- [ ] Final benchmark, video script
- [ ] **You:** record the video, three minutes or less
- [ ] All links open while logged out
- [ ] **You:** submit by 22:00 IST
- [ ] **You:** `terraform destroy` once judging can no longer need the server

## If we run late

Cut in this order: template rebuild command, shell in a failed copy, result files.
Never cut: runner kill and network block, orphan cleanup, benchmark, clean install.

## Which agent does what

| Work | Agent | Effort |
|---|---|---|
| Protocol, split logic, server, anything with keys | Main Claude session | high |
| Listener, `dp` binary (after the protocol is fixed) | Claude Sonnet, one each, in separate folders | medium |
| Controller tests on the fake | Claude Sonnet | medium |
| Review of the split and cleanup code | A fresh Claude Opus that did not write it | high |
| Lookups, link checks, video script draft | `agy` or `opencode`, free. Checked before use | low |

Phase 2 is the best one to run in parallel. Later phases touch the same code, so they mostly run one at a time.
Only one thing uses the server during a measurement.
