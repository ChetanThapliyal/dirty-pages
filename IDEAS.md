# Ideas

What we considered, and why we chose one. Dec 24, 2026.

## What the judges ask for

The virtax team judges what an entry does with virtax, how hard the problem is and how well it is built. The pitch
does not count. So an idea scores well here if it needs memory forking, not only fast VMs, and if one person can finish it by Jan 2.

## Chosen: CI that forks mid-job

One job sets up once, then splits its live VM into copies that share the test work.

- **For:** it needs a fork with memory. It solves a real cost: parallel jobs each repeat the same setup. If the split fails, a working runner remains.
- **Against:** the copies contain a live runner and its credentials, so they must be made safe. On a small server, CPU-heavy tests will not get faster.

**It has been done before, so we do not claim to be first:**

- **LayerCI, later webapp.io,** offered copies of a running VM for parallel tests. Our research says its `SPLIT` instruction did this and that the service has closed. We confirmed only the "copies of your VM" claim, on an [archived page](https://web.archive.org/web/2023/https://webapp.io/docs/layerfile-reference).
- **Morph Cloud** is reported to branch running VMs through an API.
- **A HotCloud 2014 paper** on VM fork reportedly ran database tests in parallel this way.

Check the last two at their source before the README cites them. What we can offer: self-hosted, open, inside ordinary
GitHub Actions, on virtax, with published measurements. We found no current CI product that does this, but the search was not exhaustive.

## Runner-up: Kubernetes pods as microVMs

A virtual node in Kubernetes that starts each pod as a virtax VM, with a command to fork a running pod.

- **For:** managed Kubernetes is named on the virtax roadmap. New replicas could start warm. virtax already gives logs, exec, files and names.
- **Against:** services, health checks, volumes and multi-container pods are all ours to build. Half-working Kubernetes is easy to fault. Pods in VMs already exist in Kata Containers; only the fork would be new.
- **Smallest version worth submitting:** single-container pods, logs, exec, basic networking, pod fork. Written in Go on virtax's gRPC API.
- **When we would switch:** only if gate B fails on Dec 25.

## Others

| Idea | Verdict |
|---|---|
| Serverless, one VM per request | Clear demo, but little depth and easy to copy |
| Postgres branching | At least five public entries already |
| AI agent sandboxes, or "fork, try fixes, keep the winner" | Several entries already |
| Python SDK | Several entries already |
| Finding flaky tests by replaying forks | Close to an existing entry, Ramify |
| CI runner without the split | Useful, but close to a wrapper around the API. It is our fallback |

Entry counts come from public GitHub names and descriptions on Dec 24. Private or differently named entries would not show.

## After the hackathon

- Scale-to-zero for self-hosted apps
- A Terraform provider
- Splitting across several servers
