# dp

One static binary inside the job VM. A job uses only the first command:

    dp split --copies 4 -- ./run-tests.sh --shard {index}/{total}

| Option | Default | |
|---|---|---|
| `--copies N` | 2 | Copies of this machine, each running the command once |
| `--timeout 30m` | 1h | How long the command may run in a copy |
| `--env NAME` | | Pass on a variable that is held back otherwise: `GITHUB_TOKEN`, `ACTIONS_*` and the runner's command files |

The copies start with everything the job has in memory and on disk. Files a copy writes are gone with it; only its output
and exit code come back. Exit codes: 0 every copy passed, 1 one did not, 2 wrong arguments, 3 no split was made.

The controller uses the others: `agent` passes requests on, `freeze` and `thaw` stop and release GitHub's runner around the
capture, and `clean-copy` ends the duplicate runner in a copy. [How they work together](../../docs/protocol.md).
