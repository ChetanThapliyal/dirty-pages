# Server options

Where to run virtax if not on the homelab. Prices checked Dec 24, 2026, before tax.
Converted at $1 = ₹92.91 and €1 = $1.068.

**What virtax needs:** Linux kernel 6.17 or later, `/dev/kvm`, passwordless sudo, and about 100 GB of disk with default settings.
Many cheap cloud servers have no `/dev/kvm`, so they cannot run it.

## Choice

**Google n2-standard-4 for daily work, and n2-standard-8 for the final benchmark.** The virtax team installs on Google VMs
in its nightly tests, so this is the lowest-risk option. The server is defined in [infra](../infra/README.md), stops itself
after 4 hours, and keeps a fixed address, which adds about $1.20 over ten days.

GitHub-hosted runners do the automated tests, free for a public repository.

If Google does not work out, use Scaleway EM-A610R-NVMe: a real server at the lowest price for its speed here. We have not checked its stock.

## Free

| Option | Size | Limits |
|---|---|---|
| GitHub-hosted runner, public repo | 4 vCPU, 16 GB, 14 GB disk | Erased after each job, 6 hours at most. Others have [run virtax on it](https://github.com/StephenSook/virtax-smoke-test). Too small and short-lived for daily work |
| Google trial | $300 for 90 days | New customers only. Check the CPU limit on the account |
| Azure trial | $200 for 30 days | Check that the trial allows the size you want |
| AWS new account | $100, up to $200 with tasks | The free plan covers selected services only |

## Cloud VMs: pay while they run

Stop the VM after each evening and only the disk is billed. 30 hours is ten evenings of three hours.
Virtual machines inside a VM are slower than on a real server, and virtax says the same of its own Google setup.

| Server | Size | Where | Per hour | 30 hours | 10 days nonstop |
|---|---|---|---|---|---|
| Azure D4as_v5 | 4 vCPU, 16 GB, AMD | Central India | $0.111 (₹10) | $7 (₹632) | $30 (₹2,798) |
| Azure D4s_v5 | 4 vCPU, 16 GB, Intel | Central India | $0.202 (₹19) | $10 (₹886) | $52 (₹4,827) |
| **Google n2-standard-4** | 4 vCPU, 16 GB, Intel | Iowa | $0.194 (₹18) | $9 (₹847) | $50 (₹4,636) |
| Google n2-standard-4 | 4 vCPU, 16 GB, Intel | Mumbai | $0.233 (₹22) | $10 (₹956) | $59 (₹5,508) |
| AWS m8i.xlarge | 4 vCPU, 16 GB, Intel | Mumbai | $0.223 (₹21) | $7 (₹621) | $53 (₹4,966) |
| Azure D8as_v5 | 8 vCPU, 32 GB, AMD | Central India | $0.222 (₹21) | $10 (₹941) | $57 (₹5,273) |
| **Google n2-standard-8** | 8 vCPU, 32 GB, Intel | Iowa | $0.389 (₹36) | $15 (₹1,388) | $97 (₹8,969) |
| Google n2-standard-8 | 8 vCPU, 32 GB, Intel | Mumbai | $0.467 (₹43) | $17 (₹1,606) | $115 (₹10,710) |
| AWS m8i.2xlarge | 8 vCPU, 32 GB, Intel | Mumbai | $0.445 (₹41) | $13 (₹1,242) | $107 (₹9,932) |

- Google and Azure totals include about 100 GB of disk for ten days. AWS totals do not include disk.
- Google's disk price is its US list price; Mumbai may differ. Its VM prices come from a third-party price list.
- **AMD on Azure is cheapest but riskier.** Microsoft lists nested virtualization as supported. We found no report of virtax running on it.
- **AWS:** virtax's guide says KVM needs a metal server there. [AWS now documents it](https://docs.aws.amazon.com/AWSEC2/latest/UserGuide/amazon-ec2-nested-virtualization.html)
  on M7i, M8i, C7i, C8i and others, once the option is turned on. We have not tried virtax on one.

## Real servers: pay until deleted

Best for the final benchmark, because nothing slows them down. Assume that switching one off does not stop the bill. Only deleting it does, and that erases it.

| Server | Size | Where | Per hour | 30 hours | 10 days nonstop |
|---|---|---|---|---|---|
| Scaleway EM-A116X-SSD | 4 cores, 32 GB, Xeon E3-1220 or similar | Paris | $0.082 (₹8) | must stay on | $20 (₹1,833) |
| **Scaleway EM-A610R-NVMe** | 6 cores, 32 GB, Ryzen PRO 3600 | Paris | $0.117 (₹11) | must stay on | $28 (₹2,619) |
| Vultr vbm-4c-32gb | 4 cores, 32 GB, Xeon E3-1270 | Singapore | $0.164 (₹15) | must stay on | $39 (₹3,657) |
| Vultr vbm-6c-32gb | 6 cores, 32 GB, Xeon E-2286G | Singapore | $0.253 (₹24) | must stay on | $61 (₹5,642) |
| Vultr vbm-8c-132gb | 8 cores, 128 GB, Xeon E-2288G | Mumbai, Delhi, Bangalore | $0.479 (₹45) | must stay on | $115 (₹10,681) |

- Vultr listed all of these as in stock in the places shown when we checked.
- Scaleway charges no commitment fee on hourly billing. Monthly billing adds one month's fee.
- Confirm that Ubuntu 26.04 is offered before ordering. Older images need a newer kernel first.

## Not suitable

| Option | Why |
|---|---|
| Hetzner Cloud | Its FAQ says nested virtualization is not possible |
| Google E2, N2D and Arm VMs | Google does not support nested virtualization on them |
| AWS metal servers | They work, but cost about $3.90 an hour or more in Mumbai |
| Spot or preemptible VMs | Cheap, but can be taken away in the middle of work |

Hetzner also auctions real servers. We could not read its current prices.

## Avoid surprise bills

- Set a budget alert at $20 before creating anything.
- Stop cloud VMs from the provider's console, and confirm they show as stopped. On Azure the state must be "deallocated".
- Delete the server, disk and address after Jan 2, but only once judging no longer needs a live run. The rules say the judges may ask to see one.
- Allow only SSH from outside. On a one-server install, virtax's API on port 7400 has no TLS by default.

## Sources

[Azure price API](https://prices.azure.com/api/retail/prices) ·
[Azure Dasv5](https://learn.microsoft.com/en-us/azure/virtual-machines/sizes/general-purpose/dasv5-series) ·
[AWS prices](https://aws.amazon.com/ec2/pricing/on-demand/) ·
[Google VM prices, third party](https://gcloud-compute.com/n2-standard-8.html) ·
[Google disk prices](https://cloud.google.com/compute/disks-image-pricing) ·
[Google nested virtualization](https://docs.cloud.google.com/compute/docs/instances/nested-virtualization/overview) ·
[Google trial](https://cloud.google.com/free/docs/free-cloud-features) ·
[Vultr price API](https://api.vultr.com/v2/plans-metal) ·
[Scaleway](https://www.scaleway.com/en/pricing/elastic-metal/) ·
[Hetzner FAQ](https://docs.hetzner.com/cloud/servers/faq/) ·
[GitHub runners](https://docs.github.com/en/actions/reference/runners/github-hosted-runners) ·
[virtax on Google Cloud](https://docs.virtax.dev/setup/install/google-cloud.md)
