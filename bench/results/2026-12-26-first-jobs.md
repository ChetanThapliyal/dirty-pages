# First jobs through the listener and the controller, Dec 26, 2026

Server n2-standard-4, virtax 0.1.21, at most 2 job VMs. The workflow has three jobs; each checks out the repository and runs
a Docker container. A private repository on a personal account.

| What was done | What happened |
|---|---|
| Push | Three jobs green with no manual step. The third waited for a free place |
| `kill -9` of the controller and the listener, two jobs running | Both jobs went on and ended green. The next controller had them after 3 s. GitHub refused a new session for about a minute, so the third job started late |
| Update of the controller, two jobs running | Taken up after 2 s, new session at once |
| `kill -9` of the controller only, as the service now does it | Taken up after 3 s, new session after 4 s |
| Cancel, two jobs running | Both ended as cancelled, VMs removed |
| Cancel before a runner took a job | GitHub was asked to forget both unused runners after a minute, VMs removed |

After each: no VM, network or disk left except the template's, and no runner registered at GitHub.

| Time | ms, lowest to highest, ten VMs |
|---|---|
| From GitHub's request to a running job VM | 318 to 867 |
| From GitHub's request to the runner's start | 360 to 899 |
| Removing the VM, its disk and its network | 188 to 279 |

GitHub's runner then needs about 5 s more to connect and take the job. `job_started` arrived up to 50 s late.
