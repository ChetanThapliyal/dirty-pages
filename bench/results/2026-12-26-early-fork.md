# Forking before the point is ready, Dec 26, 2026

On one server a copy does not have to wait until all of a point has reached the pool. One run, a 2 vCPU job VM with
900 MB of fresh random data in memory, on the n2-standard-4 server, virtax 0.1.21:

| After `capture` was called | ms |
|---|---|
| virtax accepts a copy of the point's disk; before, it says "it is still being made" | 344 |
| The fork answers, with the data in its memory | 927 |
| The point is `ready` | 5959 |

So the wait of a split follows the fork, not the amount of memory the job changed. The accepted copy also shows that the
instant has been taken, which `capture` does not.

One run only. The benchmark will repeat it.
