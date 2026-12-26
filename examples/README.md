# examples

| Folder | Shows |
|---|---|
| [postgres](postgres) | Postgres in Docker is started and filled with a million rows once. Four copies then each check their share |

To try one, copy `tests.sh` to the root of your repository and `split.yml` to `.github/workflows`, then push.
The workflow also splits a second time with a copy that fails on purpose, to show that the step fails.

This example shows that a split works. It is not a benchmark: its setup is short. A project with slow setup will follow.
