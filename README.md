# argo-diff

Async Go service for generating ArgoCD application diffs on GitHub Pull Requests.

## Features

- **Async Processing**: HTTP webhook server with worker pool for parallel job processing
- **OIDC Authentication**: Secure token validation using GitHub's OIDC provider
- **Smart Matching**: Automatically identifies ArgoCD applications affected by PR changes
- **Diff Generation**: Generates detailed YAML diffs with markdown formatting
- **GitHub Integration**: Posts formatted diff reports as PR comments
- **Prometheus Metrics**: Built-in metrics endpoint for monitoring

## Architecture

```
GitHub Webhook → OIDC Validation → Job Queue → Worker Pool → ArgoCD + GitHub APIs
```

### Components

- **HTTP Server** ([cmd/server/main.go](cmd/server/main.go)): Webhook endpoint, health checks, metrics
- **Config** ([pkg/config/](pkg/config/)): Environment-based configuration with validation
- **Auth** ([pkg/auth/](pkg/auth/)): OIDC token validation and JWT extraction
- **Worker** ([pkg/worker/](pkg/worker/)): Job queue types and processing logic
- **ArgoCD Client** ([pkg/argocd/](pkg/argocd/)): gRPC-Web client for ArgoCD API
- **Matcher** ([pkg/matcher/](pkg/matcher/)): Matches changed files to affected applications
- **Diff Engine** ([pkg/diff/](pkg/diff/)): Generates YAML diffs with markdown output
- **GitHub Client** ([pkg/github/](pkg/github/)): GitHub API client for PR comments

## Configuration

All configuration is via environment variables:

| Variable | Description | Default |
|----------|-------------|---------|
| `PORT` | HTTP server port | `8080` |
| `METRICS_PORT` | Metrics server port | `9090` |
| `WORKER_COUNT` | Number of worker goroutines | `1` |
| `QUEUE_SIZE` | Job queue buffer size | `100` |
| `JOB_TIMEOUT` | Maximum duration for a single diff job (Go duration, e.g. `10m`) | `10m` |
| `REPO_ALLOWLIST` | Comma-separated list of allowed repos (supports `owner/*` wildcards) | *(required)* |
| `RATE_LIMIT_PER_REPO` | Webhook requests per minute per repository (`0` = disabled) | `10` |
| `LOG_LEVEL` | Log level (`debug`, `info`, `warn`, `error`) | `info` |
| `ARGOCD_SERVER` | ArgoCD server address | `argocd-server:80` |
| `ARGOCD_PLAINTEXT` | Use plaintext (non-TLS) gRPC connection to ArgoCD | `true` |

The GitHub OIDC issuer is fixed to `https://token.actions.githubusercontent.com`.

## API

### POST /webhook

Accepts webhook payloads to generate diffs.

**Headers:**
- `Authorization: Bearer <github-oidc-token>`

**Request Body:**
```json
{
  "github_token": "ghp_...",
  "argocd_token": "argocd.token...",
  "repository": "owner/repo",
  "pr_number": 123,
  "base_ref": "abc123",
  "head_ref": "def456",
  "changed_files": ["apps/app1/deployment.yaml"],
  "workflow_name": "ArgoCD Diff",
  "dedupe_diffs": true,
  "argocd_url": "https://argocd.example.com",
  "ignore_argocd_tracking": true,
  "collapse_threshold": 3,
  "destination_clusters": ["cluster-prod", "cluster-staging"],
  "cluster_label_prefix": "cluster-",
  "no_changes_label": "no-changes"
}
```

| Field | Required | Default | Description |
|-------|----------|---------|-------------|
| `github_token` | Yes | - | GitHub token for posting PR comments |
| `argocd_token` | Yes | - | ArgoCD API token |
| `repository` | Yes | - | Repository in `owner/repo` format |
| `pr_number` | Yes | - | Pull request number |
| `base_ref` | Yes | - | Base commit SHA |
| `head_ref` | Yes | - | Head commit SHA |
| `changed_files` | Yes | - | List of changed file paths |
| `workflow_name` | No | `"ArgoCD Diff"` | Workflow identifier for comment management |
| `dedupe_diffs` | No | `true` | Deduplicate identical diffs across apps (shows "Same diff as X") |
| `argocd_url` | No | - | ArgoCD UI URL for "View in ArgoCD" links (omitted if not set) |
| `ignore_argocd_tracking` | No | `false` | **Deprecated**: Use `ignored_metadata` instead. Ignore `argocd.argoproj.io/*` labels and annotations in diffs |
| `ignored_metadata` | No | `[]` | List of label/annotation keys or prefixes to ignore in diffs. Patterns ending with `/` are prefix matches, others are exact matches. Example: `["argocd.argoproj.io/", "app.kubernetes.io/version", "helm.sh/chart"]` |
| `collapse_threshold` | No | `3` | Collapse all diffs (hide behind `<details>`) when comment parts exceed this threshold. Set to `0` to disable |
| `destination_clusters` | No | - | List of ArgoCD destination cluster names to filter on. Only apps targeting these clusters are diffed. Apps that target `https://kubernetes.default.svc` without a name match `in-cluster`. Omit to include all clusters |
| `cluster_label_prefix` | No | - | Opt-in. Label the PR with `<prefix><cluster>` (e.g. `cluster-home`) for each destination cluster with changes or diff errors. Stale labels with this prefix are removed. Apps without a destination name are skipped, except `https://kubernetes.default.svc` (`in-cluster`) |
| `no_changes_label` | No | - | Opt-in. Label the PR with this label (e.g. `no-changes`) when all diffed apps (after `destination_clusters` filtering) have no changes and no errors. Removed again when changes appear |

argo-diff treats every label starting with `cluster_label_prefix` as its own and removes it when that cluster is no longer touched, so pick a prefix that manual labels and other workflows do not use. Labels from a previous prefix are not removed. Cluster labels longer than GitHub's 50-character limit are skipped with a warning. If a job fails before diffs are complete, `no_changes_label` is removed and cluster labels are kept.

PR labels require the `github_token` to have `pull-requests: write`. GitHub creates missing labels automatically; depending on repository settings this can also require `issues: write`.

**Response:**
```json
{
  "status": "accepted",
  "message": "Job queued for owner/repo PR #123"
}
```

#### Examples

**Basic usage with custom metadata filtering:**
```json
{
  "github_token": "ghp_xxxx",
  "argocd_token": "argocd.token=xxxx",
  "repository": "owner/repo",
  "pr_number": 123,
  "base_ref": "abc123",
  "head_ref": "def456",
  "changed_files": ["charts/app/values.yaml"],
  "ignored_metadata": [
    "argocd.argoproj.io/",
    "app.kubernetes.io/version",
    "helm.sh/chart"
  ]
}
```

**Filtering only version-related labels:**
```json
{
  "github_token": "ghp_xxxx",
  "argocd_token": "argocd.token=xxxx",
  "repository": "owner/repo",
  "pr_number": 123,
  "base_ref": "abc123",
  "head_ref": "def456",
  "changed_files": ["charts/app/Chart.yaml"],
  "ignored_metadata": [
    "app.kubernetes.io/version",
    "chart.kubernetes.io/version",
    "helm.sh/chart"
  ]
}
```

**Using deprecated `ignore_argocd_tracking` (backward compatible):**
```json
{
  "github_token": "ghp_xxxx",
  "argocd_token": "argocd.token=xxxx",
  "repository": "owner/repo",
  "pr_number": 123,
  "base_ref": "abc123",
  "head_ref": "def456",
  "changed_files": ["charts/app/values.yaml"],
  "ignore_argocd_tracking": true
}
```

### GET /health

Health check endpoint.

### GET /ready

Readiness check endpoint.

### GET /metrics

Prometheus metrics endpoint (served on `METRICS_PORT`).

## Development

### Prerequisites

- Go 1.27+
- golangci-lint
- Access to an ArgoCD instance
- GitHub repository with OIDC configured

### Build

```bash
go build -o bin/argo-diff ./cmd/server
```

### Run

```bash
export REPO_ALLOWLIST="owner/repo1,owner/repo2"
./bin/argo-diff
```

### Test

```bash
go test ./...
```

### Code Quality

Before committing, always run:

```bash
go fmt ./...
go vet ./...
golangci-lint run ./...
go test ./...
```

See [AGENTS.md](AGENTS.md) for semantic commit guidelines.

## Deployment

### Helm Chart

```bash
helm install argo-diff ./charts/argo-diff \
  --set allowedRepos="myorg/*" \
  --set argocd.server="argocd-server:80"
```

### Kubernetes

See [examples/kubernetes/](examples/kubernetes/) for deployment manifests.

## GitHub Workflow Integration

Example workflow to trigger argo-diff:

```yaml
name: ArgoCD Diff
on:
  pull_request:
    paths:
      - 'applications/**'

permissions:
  id-token: write
  pull-requests: write

jobs:
  diff:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
        with:
          fetch-depth: 0

      - name: Get changed files
        id: changed
        run: |
          files=$(git diff --name-only ${{ github.event.pull_request.base.sha }} ${{ github.sha }} | jq -R -s -c 'split("\n")[:-1]')
          echo "files=$files" >> $GITHUB_OUTPUT

      - name: Get OIDC token
        id: oidc
        run: |
          token=$(curl -H "Authorization: bearer $ACTIONS_ID_TOKEN_REQUEST_TOKEN" "$ACTIONS_ID_TOKEN_REQUEST_URL&audience=argo-diff" | jq -r .value)
          echo "::add-mask::$token"
          echo "token=$token" >> $GITHUB_OUTPUT

      - name: Trigger diff
        run: |
          curl -X POST https://argo-diff.example.com/webhook?sync=true \
            -H "Authorization: Bearer ${{ steps.oidc.outputs.token }}" \
            -H "Content-Type: application/json" \
            -d '{
              "github_token": "${{ secrets.GITHUB_TOKEN }}",
              "argocd_token": "${{ secrets.ARGOCD_TOKEN }}",
              "repository": "${{ github.repository }}",
              "pr_number": ${{ github.event.pull_request.number }},
              "base_ref": "${{ github.event.pull_request.base.sha }}",
              "head_ref": "${{ github.sha }}",
              "changed_files": ${{ steps.changed.outputs.files }},
              "workflow_name": "ArgoCD Diff"
            }'
```

## License

MIT
