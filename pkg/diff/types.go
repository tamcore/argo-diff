package diff

import (
	"maps"
	"slices"

	appv1 "github.com/argoproj/argo-cd/v3/pkg/apis/application/v1alpha1"
)

// AppInfo contains metadata about an ArgoCD application for diff generation
type AppInfo struct {
	Name                 string
	Namespace            string
	DestinationNamespace string // destination namespace from app.Spec.Destination.Namespace
	Cluster              string // destination cluster name; empty if only an external server URL is set
	Server               string // ArgoCD server URL for generating links
	Status               string // Synced, OutOfSync, Unknown
	Health               string // Healthy, Progressing, Degraded, Suspended, Missing, Unknown
}

// NewAppInfo creates AppInfo from an ArgoCD application
func NewAppInfo(app *appv1.Application, serverURL string) *AppInfo {
	info := &AppInfo{
		Name:                 app.Name,
		Namespace:            app.Namespace,
		DestinationNamespace: app.Spec.Destination.Namespace,
		Cluster:              destinationCluster(app.Spec.Destination),
		Server:               serverURL,
		Status:               "Unknown",
		Health:               "Unknown",
	}

	if app.Status.Sync.Status != "" {
		info.Status = string(app.Status.Sync.Status)
	}

	if app.Status.Health.Status != "" {
		info.Health = string(app.Status.Health.Status)
	}

	return info
}

func destinationCluster(dest appv1.ApplicationDestination) string {
	if dest.Name != "" {
		return dest.Name
	}
	if dest.Server == appv1.KubernetesInternalAPIServerAddr {
		return "in-cluster"
	}
	return ""
}

// StatusEmoji returns the emoji for sync status
func (a *AppInfo) StatusEmoji() string {
	switch a.Status {
	case "Synced":
		return "✅"
	case "OutOfSync":
		return "❌"
	default:
		return "❓"
	}
}

// HealthEmoji returns the emoji for health status
func (a *AppInfo) HealthEmoji() string {
	switch a.Health {
	case "Healthy":
		return "💚"
	case "Progressing":
		return "🔄"
	case "Degraded":
		return "💔"
	case "Suspended":
		return "⏸️"
	case "Missing":
		return "❓"
	default:
		return "❓"
	}
}

// ArgoURL returns the URL to view the application in ArgoCD UI
func (a *AppInfo) ArgoURL() string {
	if a.Server == "" {
		return ""
	}
	// Remove trailing slash if present
	server := a.Server
	if len(server) > 0 && server[len(server)-1] == '/' {
		server = server[:len(server)-1]
	}
	// ArgoCD UI URL format
	return server + "/applications/" + a.Namespace + "/" + a.Name
}

// DiffResult contains the result of diffing an application
type DiffResult struct {
	AppInfo      *AppInfo
	Diffs        []string // Individual resource diffs
	HasChanges   bool
	ErrorMessage string
	// Resource change counts
	ResourcesAdded    int
	ResourcesModified int
	ResourcesDeleted  int
	// Deduplication info (set during report generation)
	DuplicateOf string // Name of the app this is a duplicate of (empty if not a duplicate)
}

// DiffOptions contains options for diff generation
type DiffOptions struct {
	IgnoreArgocdTracking bool     // Deprecated: Use IgnoredMetadata instead. Remove argocd.argoproj.io/* labels/annotations before comparing
	IgnoredMetadata      []string // List of label/annotation keys or prefixes to ignore (e.g., "argocd.argoproj.io/", "app.kubernetes.io/version")
}

// DiffReport contains the complete diff report for all applications
type DiffReport struct {
	WorkflowName  string
	Timestamp     string
	TotalApps     int
	AppsWithDiffs int
	Results       []*DiffResult
	DedupeDiffs   bool // Whether to deduplicate identical diffs
}

// TouchedClusters returns the sorted, unique destination clusters of apps that
// have changes or failed to diff (and therefore might have changes).
func TouchedClusters(results []*DiffResult) []string {
	seen := map[string]bool{}
	for _, r := range results {
		if r.AppInfo == nil || r.AppInfo.Cluster == "" || (!r.HasChanges && r.ErrorMessage == "") {
			continue
		}
		seen[r.AppInfo.Cluster] = true
	}
	return slices.Sorted(maps.Keys(seen))
}

// NothingChanges reports whether every app diffed successfully without changes.
func NothingChanges(results []*DiffResult) bool {
	return !slices.ContainsFunc(results, func(r *DiffResult) bool {
		return r.HasChanges || r.ErrorMessage != ""
	})
}
