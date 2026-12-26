# infra

One Google Cloud server for virtax: 4 vCPU, 16 GB, 100 GB disk, Ubuntu 26.04, nested virtualization on.

## First time

```bash
cp terraform.tfvars.example terraform.tfvars   # then fill it in
export GCP=default                             # the gcloud configuration whose billing account pays
gcloud services enable compute.googleapis.com --project YOUR_PROJECT_ID --configuration $GCP
terraform init
```

## Every day

Google access lasts an hour, so get it again in each new terminal:

```bash
export GOOGLE_OAUTH_ACCESS_TOKEN=$(gcloud auth print-access-token --configuration $GCP)
```

| To | Run |
|---|---|
| Create or start | `terraform apply` |
| Stop, keep everything | `terraform apply -var running=false` |
| Use 8 vCPU for a benchmark | `terraform apply -var machine_type=n2-standard-8` |
| Delete everything | `terraform destroy` |

Changing the machine type restarts the server. The next plain `terraform apply` returns it to 4 vCPU.

**Stop at night, destroy at the end.** `destroy` erases the disk, and virtax with it.

## Good to know

- Google stops the server 4 hours after each start. Change `max_hours` for longer.
- Only SSH is open, and only to the address you ran Terraform from. If your address changes, run `terraform apply` again.
- The server's address stays the same until you destroy it.
- `terraform.tfstate` is the only record of what was created. Do not delete it while the server exists. It is not in git.
