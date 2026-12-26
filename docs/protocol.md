# How the parts talk

Three programs: the **listener** (Go) speaks to GitHub, the **controller** (TypeScript) owns every VM, and **`dp`** (Go) runs
inside the job VM. This page is the contract between them. Change it first, then the code.

```
listener  <--stdin/stdout-->  controller  <--virtax exec streams-->  dp agent  <--unix socket-->  dp split
```

## Common rules

- One JSON object per line, UTF-8, at most 256 KiB. Every object has a `type`.
- Unknown fields are ignored. An unknown `type` is logged and ignored.
- Standard error is for logs only. A log never contains a runner configuration, an environment value or a job's output.
- Ids are chosen by the side that asks, and are unique for the life of the job.

## 1. Listener and controller

The controller starts the listener as a child process. When its standard input closes, the listener ends.
The listener keeps no state: it can be killed and started again at any time.

Listener to controller:

| `type` | Fields | Meaning |
|---|---|---|
| `ready` | `scaleSetId`, `name` | Connected to GitHub |
| `demand` | `assigned` | GitHub wants this many runners now. **A target, not an event:** sent with every message, repeated or skipped harmlessly |
| `runner` | `name`, `jit` | Answer to `new_runner`. `jit` is a secret for one job |
| `runner_failed` | `name`, `error` | The configuration could not be made |
| `runner_removed` | `name`, `removed`, `error` | Answer to `remove_runner`. `removed` is false when the runner is running a job or the call failed: then its VM stays |
| `job_started` | `name`, `jobId`, `repository`, `runId`, `job` | The runner `name` took a job. **May come up to 50 seconds late**, even with the job's end, so nothing may wait for it |
| `job_completed` | `name`, `jobId`, `result` | It ended. May arrive twice, or for a runner that no longer exists |

Controller to listener:

| `type` | Fields | Meaning |
|---|---|---|
| `capacity` | `max` | How many job VMs may exist. The first line sent. Passed on to GitHub |
| `new_runner` | `name` | Make a one-job runner configuration |
| `remove_runner` | `name` | Forget a runner that never took a job |

The controller keeps `min(assigned, max)` job VMs. It forks the template and asks for the runner's configuration at the
same time, then starts the runner. A job VM ends when its runner process ends, whatever GitHub's messages say.

If the listener ends, the controller starts it again after 1, 2, 4 ... at most 60 seconds. Running jobs are not touched.

## 2. Controller and job VM

All of it runs over virtax's `exec`, as root unless said. It needs no network in the VM.

| Command | Lives | Does |
|---|---|---|
| `dp agent` | As long as the job. Started with `keep` and the name `dp-agent`, so a restarted controller joins it again | Passes split requests and output between `dp split` and the controller |
| `dp freeze --pid N` | Short | Moves process N, its parents and the agent into the cgroup `dp-frozen`, freezes it, and answers once all are frozen. Fails if any process of GitHub's runner is outside |
| `dp thaw` | Short | Thaws that cgroup and moves the processes back to where they were. Had they stayed, what a later step starts would be in the group too, and be killed in the next copies |
| `dp clean-copy` | Short, only in a copy | Kills the frozen processes, waits for `populated 0` in `cgroup.events` (the process list empties earlier), checks that no runner is alive, removes the runner's credentials and step files, writes a new `/etc/machine-id` |
| `run.sh` | As long as the job, as user `runner` | GitHub's runner. Its configuration arrives on standard input, never as an argument |

Each short command prints one JSON line: `{"type":"ok", ...}` or `{"type":"error","error":"..."}`.

**Nothing inside a VM ever thaws on its own.** A copy contains a duplicate of the agent. If the agent had a timer that
thawed the runner, the duplicate would have it too. So the agent is frozen with the runner, and only the controller,
from outside, thaws. The time limit on a freeze is the controller's.

Agent to controller:

| `type` | Fields | Meaning |
|---|---|---|
| `hello` | | Answer to `reset`. The controller ignores everything the agent said before it |
| `split` | `id`, `pid`, `user`, `copies`, `command`, `cwd`, `env`, `timeout`, `files` | A step asks for a split. `pid` and `user` are the caller's, told by the kernel and not by the caller. `timeout` is in seconds, for each copy's command. `files` are the paths and patterns to bring back, if any |
| `cancel` | `id` | `dp split` went away: the job was cancelled or the step ended |

Controller to agent:

| `type` | Fields | Meaning |
|---|---|---|
| `reset` | | First line after a start or a join. Every split ends; its step fails |
| `refused` | `id`, `error` | No split was made. The job is untouched |
| `started` | `id`, `ms` | The point is taken and the runner runs again |
| `copy_started` | `id`, `copy`, `ms` | The copy is clean and its command begins |
| `output` | `id`, `copy`, `stream`, `data` | Bytes a copy wrote, base64, at most 32 KiB. `stream` is `out` or `err` |
| `files` | `id`, `copy`, `data` | A piece of the tar with the files of a copy, base64, at most 32 KiB |
| `copy_done` | `id`, `copy`, `outcome`, `code`, `ms`, `error` | Sent exactly once per copy |
| `split_done` | `id`, `outcome` | Last line of a split |

## 3. A split, in order

1. `dp split` connects to `/run/dp/agent.sock`, which only the job's user and root can open, and sends its request. The connection stays open: when it ends early, that is a `cancel`.
2. The controller refuses more copies than `DP_MAX_COPIES`, the limit for all jobs together. If other splits hold the places now, or another split
   of this job runs, it waits its turn; the job is not frozen meanwhile. A copy cannot ask: its agent is dead.
3. `dp freeze`. If it does not answer ok, the controller thaws and refuses.
4. Capture, then copy the point's boot disk, asking again while virtax says it "is still being made". `capture` itself returns
   before the instant is taken; the first accepted copy shows that it has been. After 5 minutes the controller gives up.
   Waiting for the point to be **ready** is not needed on one server: that is when all of it has reached the pool, seconds later.
5. `dp thaw`, always, also after a failure. GitHub's runner renews its job every 60 seconds and each renewal is good for 10 minutes.
6. For each copy, at the same time: copy the disk (the first is made already), make a network, start the VM from the point with outbound traffic off.
7. `dp clean-copy`. It first checks that the runner is still frozen, so a wrong step 4 would show. If it does not answer ok, the copy is `lost`, and its command is never run.
8. Run the command as `runner`, in the step's folder, with the step's environment as cleaned below.
9. If files were asked for, run `dp pack` in the same folder, as the same user, and pass its tar on. This happens after a failed command too, but not after a timeout.
10. Remove the copy, its disk and its network. After the last one, remove the point.

### Files

`dp split` unpacks each copy's tar into `dp-files/N`. It writes nothing outside that folder and takes plain files only, 256 MiB per copy at most.
A pattern that matches nothing is only mentioned. But a copy whose files did not all arrive does not count as passed.

### Outcomes

| `outcome` | When |
|---|---|
| `passed` | The command ended with 0 |
| `failed` | It ended with another code, given in `code` |
| `timed_out` | It ran longer than `timeout` |
| `cancelled` | The job was cancelled, or the step ended |
| `lost` | Anything else: the copy never started, could not be cleaned, or stopped answering |

A copy that passed but could not send its files is `lost`.

`dp split` ends with 0 if every copy passed, 1 if any did not, 2 for wrong arguments and 3 if no split was made.

### The command

`{index}` and `{total}` in the arguments are replaced; `DP_INDEX` and `DP_TOTAL` are set too. The index starts at **1**.

`dp split` sends its environment without these: `GITHUB_TOKEN`, every `ACTIONS_*` variable, and the paths of the runner's
command files (`GITHUB_ENV`, `GITHUB_OUTPUT`, `GITHUB_PATH`, `GITHUB_STATE`, `GITHUB_STEP_SUMMARY`), which lead nowhere in a copy.
`--env NAME` lets one through.

This keeps secrets from being passed on by accident. It is not a wall: a copy has the original's memory, so treat it as
holding every secret the job holds.

## 4. After a crash

Everything the controller makes in virtax carries labels. The labels are its only record.

| Label | Value |
|---|---|
| `dp.role` | `template`, `job` or `copy`. Disks, networks and points carry the role of what they were made for |
| `dp.job` | The runner's name |
| `dp.split` | The split's id, on everything made for a split |

When it starts, before it takes work, the controller:

1. thaws every job VM that is frozen;
2. removes every copy and every split's point, disk and network;
3. joins the agent of each job VM whose runner still runs and sends `reset`, so a step that waits for a split fails and the job goes on;
4. removes every other job VM.
