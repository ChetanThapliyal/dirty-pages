# listener

Receives jobs from GitHub through [`actions/scaleset`](https://github.com/actions/scaleset) and passes them to the controller
as JSON lines ([protocol](../../docs/protocol.md)). It holds the GitHub App's key and never touches virtax. It makes the scale
set when there is none.

    go test -race ./... && CGO_ENABLED=0 go build -o bin/listener ./cmd/listener

| Setting | |
|---|---|
| `DP_GITHUB_URL` | `https://github.com/OWNER/REPO` |
| `DP_APP_CLIENT_ID`, `DP_APP_INSTALLATION_ID` | The GitHub App. It needs repository Administration, read and write |
| `DP_APP_KEY_FILE` | File with the App's private key |
| `DP_SCALE_SET` | Name of the scale set, which is what a workflow puts in `runs-on` |

Exit codes: 0 after a stop, 1 when GitHub refuses for good or cannot be reached, 2 for wrong settings.
