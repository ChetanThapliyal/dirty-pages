# controller

The only part that calls virtax. For each job GitHub has, it forks a VM from the template, starts GitHub's runner in it
and removes the VM when the runner ends. `dp split` will be added here.

| File | Holds |
|---|---|
| `src/main.ts` | Settings, start and stop. `node dist/main.js clean` removes everything of ours but the template |
| `src/pool.ts` | How many VMs there should be, and what becomes of each |
| `src/vms.ts` | Every call to virtax |
| `src/listener.ts` | Runs the listener and talks to it |

It keeps no state of its own: labels on the VMs are the only record, so it can be killed at any moment. The next one takes
up the jobs that run and removes the rest.

    npm ci && npm run check && npm test     # Node 22.18 or later

Tests run on the fake cluster in virtax's SDK. `scripts/install-controller.sh` puts it on a server.

| Setting | Default | |
|---|---|---|
| `VIRTAX_API`, `VIRTAX_API_KEY` | | The cluster |
| `DP_LISTENER` | `listener` | The listener program. Its own settings are in [its README](../cmd/listener/README.md) |
| `DP_MAX_JOBS` | 2 | Job VMs at once |
| `DP_IDLE_SECONDS` | 60 | How long a runner nobody needs is kept |
| `DP_JOB_MINUTES` | 360 | How long a job may run |
