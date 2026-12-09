package matcher

import (
	"log/slog"
	"path/filepath"
	"slices"
	"strings"

	appv1 "github.com/argoproj/argo-cd/v3/pkg/apis/application/v1alpha1"
	"github.com/tamcore/argo-diff/pkg/argocd"
)

// MatchResult contains information about a matched application
type MatchResult struct {
	App          *appv1.Application
	MatchedPaths []string // Which changed files triggered the match
	MatchReason  string   // Why the app was matched (source path, app definition, etc.)
}

// MatchApplications returns applications affected by changed files.
// If destinationClusters is non-empty, only apps targeting one of those cluster names are included.
func MatchApplications(apps []*appv1.Application, repo string, changedFiles []string, destinationClusters []string) []*appv1.Application {
	results := MatchApplicationsWithDetails(apps, repo, changedFiles, destinationClusters)
	matched := make([]*appv1.Application, 0, len(results))
	for _, r := range results {
		matched = append(matched, r.App)
	}
	return matched
}

// MatchApplicationsWithDetails returns applications affected by changed files with match details.
// If destinationClusters is non-empty, only apps targeting one of those cluster names are included.
func MatchApplicationsWithDetails(apps []*appv1.Application, repo string, changedFiles []string, destinationClusters []string) []*MatchResult {
	slog.Debug("Starting application matching",
		"repo", repo,
		"normalizedRepo", normalizeRepoURL(repo),
		"changedFiles", len(changedFiles),
		"totalApps", len(apps),
		"destinationClusters", destinationClusters)

	clusterSet := buildClusterSet(destinationClusters)

	var results []*MatchResult
	for _, app := range apps {
		if len(clusterSet) > 0 && !clusterSet[argocd.DestinationCluster(app.Spec.Destination)] {
			continue
		}
		if result := matchApp(app, repo, changedFiles); result != nil {
			results = append(results, result)
		}
	}

	slog.Debug("Matching complete", "matchedApps", len(results))
	return results
}

// matchApp checks if an application is affected by the changed files and returns match details
func matchApp(app *appv1.Application, repo string, changedFiles []string) *MatchResult {
	result := &MatchResult{
		App:          app,
		MatchedPaths: []string{},
	}

	// Check if any changed file is an application definition file for this app
	for _, file := range changedFiles {
		if isAppDefinitionFile(file, app.Name) {
			result.MatchedPaths = append(result.MatchedPaths, file)
			result.MatchReason = "application definition changed"
		}
	}

	// Check source paths
	if app.Spec.Source != nil {
		if paths := matchesSourceWithPaths(app.Spec.Source, repo, changedFiles); len(paths) > 0 {
			result.MatchedPaths = append(result.MatchedPaths, paths...)
			if result.MatchReason == "" {
				result.MatchReason = "source path match"
			}
		}
	}

	// Check multi-source paths
	for _, source := range app.Spec.Sources {
		if paths := matchesSourceWithPaths(&source, repo, changedFiles); len(paths) > 0 {
			result.MatchedPaths = append(result.MatchedPaths, paths...)
			if result.MatchReason == "" {
				result.MatchReason = "multi-source path match"
			}
		}
	}

	if len(result.MatchedPaths) > 0 {
		// Deduplicate matched paths
		result.MatchedPaths = uniqueStrings(result.MatchedPaths)
		return result
	}

	return nil
}

// isAppDefinitionFile checks if a file is an application definition for the given app name
// Matches patterns like:
// - applications/<app_name>.yaml
// - applications/<app_name>.yml
// - applications/*/<app_name>.yaml
// - apps/<app_name>.yaml
//
// Known limitation: this matches by filename only, regardless of which
// repository the application's sources track (app-of-apps definitions may
// live in a different repository than the app's sources). A file named
// after an unrelated app in another allowlisted repository can therefore
// trigger a spurious diff for that app.
func isAppDefinitionFile(file, appName string) bool {
	file = strings.TrimPrefix(file, "/")
	base := filepath.Base(file)
	dir := filepath.Dir(file)

	// Check if filename matches app name
	expectedNames := []string{
		appName + ".yaml",
		appName + ".yml",
	}

	nameMatches := slices.Contains(expectedNames, base)

	if !nameMatches {
		return false
	}

	// Check if it's in an applications directory
	appDirs := []string{"applications", "apps", "argocd", "argo-cd"}
	for _, appDir := range appDirs {
		// Direct: applications/<app>.yaml
		if dir == appDir {
			return true
		}
		// Nested: applications/group/<app>.yaml
		if strings.HasPrefix(dir, appDir+"/") {
			return true
		}
	}

	return false
}

// matchesSourceWithPaths checks if a source matches the repository and returns matched file paths
func matchesSourceWithPaths(source *appv1.ApplicationSource, repo string, changedFiles []string) []string {
	if source == nil {
		return nil
	}

	sourceRepo := normalizeRepoURL(source.RepoURL)
	targetRepo := normalizeRepoURL(repo)

	slog.Debug("Comparing repos",
		"sourceRepoURL", source.RepoURL,
		"sourceRepoNormalized", sourceRepo,
		"targetRepo", repo,
		"targetRepoNormalized", targetRepo,
		"sourcePath", source.Path)

	if sourceRepo != targetRepo {
		return nil
	}

	// If no path specified, any change in the repo matches
	if source.Path == "" {
		return changedFiles
	}

	sourcePath := strings.TrimPrefix(source.Path, "/")
	var matched []string

	for _, file := range changedFiles {
		file = strings.TrimPrefix(file, "/")

		// Direct path match
		if strings.HasPrefix(file, sourcePath+"/") || file == sourcePath {
			matched = append(matched, file)
			continue
		}

		// Glob pattern match
		if strings.Contains(sourcePath, "*") {
			if match, _ := filepath.Match(sourcePath, file); match {
				matched = append(matched, file)
				continue
			}
			fileDir := filepath.Dir(file)
			if match, _ := filepath.Match(sourcePath, fileDir); match {
				matched = append(matched, file)
				continue
			}
		}
	}

	return matched
}

// normalizeRepoURL normalizes a repository URL for comparison
func normalizeRepoURL(url string) string {
	url = strings.ToLower(strings.TrimSpace(url))
	url = strings.TrimSuffix(url, ".git")
	url = strings.TrimSuffix(url, "/")
	// Remove protocol prefixes first
	url = strings.TrimPrefix(url, "https://")
	url = strings.TrimPrefix(url, "http://")
	url = strings.TrimPrefix(url, "ssh://")
	// Handle SSH format (git@github.com:user/repo)
	url = strings.TrimPrefix(url, "git@")

	// Separate host from path. The host part may be "host:port" or, for
	// scp-like syntax, "host:path" - in both cases the colon belongs to the
	// host segment and must not leak into the path comparison.
	if colon := strings.Index(url, ":"); colon != -1 {
		host, rest := url[:colon], url[colon+1:]
		// Strip a numeric port (host:443/owner/repo); otherwise it's
		// scp-like syntax where the colon separates host and path
		if slash := strings.Index(rest, "/"); slash != -1 && isDigits(rest[:slash]) {
			url = host + rest[slash:]
		} else {
			url = host + "/" + rest
		}
	}

	// Handle short format (owner/repo) - assume github.com
	if !strings.Contains(url, "/") || strings.Count(url, "/") == 1 {
		// If it's just owner/repo without a host, don't add one
		// Let the comparison work on just the owner/repo part
		if !strings.Contains(url, ".") {
			// No dots means no host - extract just the path
			return url
		}
	}
	// If full URL with host, extract just owner/repo for comparison
	parts := strings.Split(url, "/")
	if len(parts) >= 3 {
		// Has host like github.com/owner/repo - return just owner/repo
		return strings.Join(parts[1:], "/")
	}
	return url
}

// isDigits reports whether s is non-empty and consists only of ASCII digits
func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// uniqueStrings returns a deduplicated slice of strings
func uniqueStrings(input []string) []string {
	seen := make(map[string]bool)
	result := make([]string, 0, len(input))
	for _, s := range input {
		if !seen[s] {
			seen[s] = true
			result = append(result, s)
		}
	}
	return result
}

// buildClusterSet builds a lookup set from a slice of cluster names.
// Returns an empty map when no clusters are specified (meaning no filtering).
func buildClusterSet(clusters []string) map[string]bool {
	if len(clusters) == 0 {
		return nil
	}
	set := make(map[string]bool, len(clusters))
	for _, c := range clusters {
		if c != "" {
			set[c] = true
		}
	}
	return set
}
