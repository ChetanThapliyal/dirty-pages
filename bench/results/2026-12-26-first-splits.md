# First splits with `dp split`, Dec 26, 2026

Server n2-standard-4, virtax 0.1.21, 2 vCPU and 2 GB job VMs, real GitHub jobs in a private repository.

The job starts Postgres in Docker, fills a table with a million rows, and runs `dp split --copies 4`. Each copy counts its share.

| Checked in all four copies | Result |
|---|---|
| Same Postgres process as before the split, all its rows | yes |
| GitHub's runner | gone |
| Tokens in the environment | none |
| GitHub reachable | no |
| Machine id | its own |
| Splitting again | refused |

Afterwards the job went on with its own Postgres and split a second time; one copy failed on purpose, and the step failed.

| Time | Four copies, two runs | Two copies, eight splits |
|---|---|---|
| Runner frozen | 947 and 596 ms | 316 to 1606 ms |
| From the thaw to the start of the command in a copy | 1838 to 2201 ms | 1267 to 2144 ms |

The four copies used all processors of this server, and the first query in a fresh copy was slow: about 5 to 7 s for the count.
This is not a benchmark, and there is no comparison with separate jobs here.

## Disturbed on purpose

| What was done during a split | What happened |
|---|---|
| `kill -9` of the controller, two jobs split | Both steps failed after 3 s with "lost touch with the copies". The next controller removed the copies, both jobs went on, and their next step split again |
| Workflow cancelled, two jobs split | All four copies ended as cancelled. Nothing was left |
| One copy stopped from outside | That copy was `lost`, the other one ran on |
| Packets recorded at the server, four copies | The copies sent nothing, except the one request made in a copy to test the recording |
