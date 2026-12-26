# Fork timing, 2026-12-26

Google n2-standard-4 (nested virtualization), 100 GB pd-balanced, kernel 7.0.0-1022-gcp, virtax 0.1.21. Run on the server with [time-fork.sh](../../scripts/time-fork.sh): `MB=<size> MEMORY=3G ./time-fork.sh 2 3`. One run per size.

```text
NAME    SIZE
loop0 270.9M
loop1  66.8M
loop2  32.5M
sda     100G
=== 256 MB
image to disk      9449 ms
cold start         running 2020 ms, first answer 5515 ms
source             0a7bc3da260d2ff7 pid=1 up=3.0s mem=256MB host=ft-10495-src
check overhead     exec alone 15 ms, exec + python check 104 ms (on a warm machine)
capture: first, 256 MB in use               ready   2832 ms,   462 MB written
capture: again, little changed              ready    119 ms,    16 MB written
capture: again, 256 MB more filled          ready   1756 ms,   291 MB written

 disk create answer  total | answer (ms)
   16    141    445    602 | 0a7bc3da260d2ff7 pid=1 up=9.8s mem=512MB host=ft-10495-f1
   18    126    445    589 | 0a7bc3da260d2ff7 pid=1 up=9.8s mem=512MB host=ft-10495-f2

3 at once:
   25    305    646    976 | 0a7bc3da260d2ff7 pid=1 up=10.0s mem=512MB host=ft-10495-q2
   24    200    765    989 | 0a7bc3da260d2ff7 pid=1 up=10.1s mem=512MB host=ft-10495-q3
   24    229    789   1042 | 0a7bc3da260d2ff7 pid=1 up=10.2s mem=512MB host=ft-10495-q1
all 3 answered in 1049 ms
capture: of a fork, little changed          ready    153 ms,    30 MB written
capture: of a fork, 256 MB more filled      ready   1754 ms,   292 MB written
source afterwards  0a7bc3da260d2ff7 pid=1 up=19.2s mem=512MB host=ft-10495-src
=== 1024 MB
image to disk      9819 ms
cold start         running 2266 ms, first answer 14661 ms
source             67ceb519cd5efb0a pid=1 up=12.0s mem=1024MB host=ft-11259-src
check overhead     exec alone 15 ms, exec + python check 102 ms (on a warm machine)
capture: first, 1024 MB in use              ready   7790 ms,  1245 MB written
capture: again, little changed              ready    126 ms,    14 MB written
capture: again, 256 MB more filled          ready   1741 ms,   291 MB written

 disk create answer  total | answer (ms)
   18    150    446    614 | 67ceb519cd5efb0a pid=1 up=23.8s mem=1280MB host=ft-11259-f1
   19    151    456    626 | 67ceb519cd5efb0a pid=1 up=23.8s mem=1280MB host=ft-11259-f2

3 at once:
   27    261    623    911 | 67ceb519cd5efb0a pid=1 up=24.0s mem=1280MB host=ft-11259-q2
   28    201    754    983 | 67ceb519cd5efb0a pid=1 up=24.1s mem=1280MB host=ft-11259-q1
   26    307    730   1063 | 67ceb519cd5efb0a pid=1 up=24.1s mem=1280MB host=ft-11259-q3
all 3 answered in 1070 ms
capture: of a fork, little changed          ready    171 ms,    30 MB written
capture: of a fork, 256 MB more filled      ready   1756 ms,   291 MB written
source afterwards  67ceb519cd5efb0a pid=1 up=33.2s mem=1280MB host=ft-11259-src
=== 2048 MB
image to disk      9880 ms
cold start         running 2189 ms, first answer 25957 ms
source             d0cb391311ec4666 pid=1 up=23.4s mem=2048MB host=ft-12138-src
check overhead     exec alone 13 ms, exec + python check 99 ms (on a warm machine)
capture: first, 2048 MB in use              ready  14362 ms,  2281 MB written
capture: again, little changed              ready    129 ms,    19 MB written
capture: again, 256 MB more filled          ready   1793 ms,   293 MB written

 disk create answer  total | answer (ms)
   15    172    450    637 | d0cb391311ec4666 pid=1 up=41.8s mem=2304MB host=ft-12138-f1
   23    164    453    640 | d0cb391311ec4666 pid=1 up=41.8s mem=2304MB host=ft-12138-f2

3 at once:
   28    278    639    945 | d0cb391311ec4666 pid=1 up=42.0s mem=2304MB host=ft-12138-q1
   25    228    781   1034 | d0cb391311ec4666 pid=1 up=42.1s mem=2304MB host=ft-12138-q3
   28    340    674   1042 | d0cb391311ec4666 pid=1 up=42.0s mem=2304MB host=ft-12138-q2
all 3 answered in 1050 ms
capture: of a fork, little changed          ready    163 ms,    31 MB written
capture: of a fork, 256 MB more filled      ready   1799 ms,   291 MB written
source afterwards  d0cb391311ec4666 pid=1 up=51.3s mem=2304MB host=ft-12138-src
No machines.
No disks.
No points.
No networks.
```
