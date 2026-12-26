# Job VM

The VM every job starts from. It is not a published image: virtax fetches images from registries only, and we want this
to be rebuilt without one. [build-template.sh](../../scripts/build-template.sh) starts GitHub's own runner image, adds the
two files below, waits until Docker answers, and captures a point. Jobs are forks of that point.

| File | Runs | Does |
|---|---|---|
| `init` | As the VM's main process | Mounts cgroups, makes the runtime folders, runs `provision`, keeps Docker running |
| `provision` | Once, while the template is built | Installs what the image lacks. Add tools your jobs need here |

The base image is pinned in `build-template.sh`. GitHub stops accepting old runner versions, so raise it from time to time.
Nothing secret may be in the template: every job starts with a copy of its memory and disk.
