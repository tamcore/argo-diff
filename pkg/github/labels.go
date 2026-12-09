package github

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/google/go-github/v88/github"
	"github.com/tamcore/argo-diff/pkg/metrics"
)

// MaxLabelLength is the maximum length of a GitHub label name.
const MaxLabelLength = 50

// LabelOptions configures PR label management. An empty field disables that feature.
type LabelOptions struct {
	ClusterPrefix  string // e.g. "cluster-": adds "cluster-<name>" per touched cluster
	NoChangesLabel string // e.g. "no-changes": added when no app has changes
}

// Enabled reports whether any label feature is enabled.
func (o LabelOptions) Enabled() bool {
	return o.ClusterPrefix != "" || o.NoChangesLabel != ""
}

// Validate checks user-supplied label options.
func (o LabelOptions) Validate() error {
	if !isValidLabel(o.ClusterPrefix) || utf8.RuneCountInString(o.ClusterPrefix) >= MaxLabelLength {
		return fmt.Errorf("cluster_label_prefix must be shorter than %d characters, without control characters or surrounding whitespace", MaxLabelLength)
	}
	if !isValidLabel(o.NoChangesLabel) || utf8.RuneCountInString(o.NoChangesLabel) > MaxLabelLength {
		return fmt.Errorf("no_changes_label must be at most %d characters, without control characters or surrounding whitespace", MaxLabelLength)
	}
	if o.ClusterPrefix != "" && o.isManagedCluster(o.NoChangesLabel) {
		return fmt.Errorf("no_changes_label must not start with cluster_label_prefix")
	}
	return nil
}

func isValidLabel(s string) bool {
	return utf8.ValidString(s) && strings.TrimSpace(s) == s && !strings.ContainsFunc(s, unicode.IsControl) && s != "." && s != ".."
}

// foldLabel maps each rune to the smallest rune of its simple case-folding
// orbit, so equal results match strings.EqualFold.
func foldLabel(s string) string {
	return strings.Map(func(r rune) rune {
		m := r
		for f := unicode.SimpleFold(r); f != r; f = unicode.SimpleFold(f) {
			m = min(m, f)
		}
		return m
	}, s)
}

func (o LabelOptions) isManagedCluster(label string) bool {
	return o.ClusterPrefix != "" && strings.HasPrefix(foldLabel(label), foldLabel(o.ClusterPrefix))
}

func (o LabelOptions) isManaged(label string) bool {
	return o.isManagedCluster(label) || (o.NoChangesLabel != "" && foldLabel(label) == foldLabel(o.NoChangesLabel))
}

func (o LabelOptions) desired(clusters []string, noChanges bool) []string {
	var labels []string
	if o.ClusterPrefix != "" {
		for _, c := range clusters {
			label := o.ClusterPrefix + c
			if utf8.RuneCountInString(label) > MaxLabelLength || !isValidLabel(label) {
				slog.Warn("Skipping invalid cluster label", "label", label)
				continue
			}
			labels = append(labels, label)
		}
	}
	if o.NoChangesLabel != "" && noChanges {
		labels = append(labels, o.NoChangesLabel)
	}
	return labels
}

// planLabels returns the labels to add and remove so the managed labels on
// the PR match desired. GitHub label names are case-insensitive.
func planLabels(current, desired []string, opts LabelOptions) (add, remove []string) {
	have := map[string]bool{}
	for _, l := range current {
		have[foldLabel(l)] = true
	}
	want := map[string]bool{}
	for _, l := range desired {
		key := foldLabel(l)
		if !have[key] && !want[key] {
			add = append(add, l)
		}
		want[key] = true
	}
	for _, l := range current {
		if opts.isManaged(l) && !want[foldLabel(l)] {
			remove = append(remove, l)
		}
	}
	return add, remove
}

// SyncLabels adds and removes managed labels on a PR. clusters are the
// touched destination clusters; noChanges means no app has changes.
func (c *Client) SyncLabels(ctx context.Context, prNumber int, opts LabelOptions, clusters []string, noChanges bool) error {
	if !opts.Enabled() {
		return nil
	}

	current, err := c.listLabels(ctx, prNumber)
	if err != nil {
		return err
	}

	add, remove := planLabels(current, opts.desired(clusters, noChanges), opts)

	var errs []error
	if len(add) > 0 {
		_, _, err := c.client.Issues.AddLabelsToIssue(ctx, c.owner, c.repo, prNumber, add)
		metrics.RecordGithubCall("add_labels", err)
		if err != nil {
			errs = append(errs, fmt.Errorf("add labels %v: %w", add, err))
		}
	}

	for _, label := range remove {
		resp, err := c.client.Issues.RemoveLabelForIssue(ctx, c.owner, c.repo, prNumber, url.PathEscape(label))
		if resp != nil && resp.StatusCode == http.StatusNotFound {
			err = nil
		}
		metrics.RecordGithubCall("remove_label", err)
		if err != nil {
			errs = append(errs, fmt.Errorf("remove label %q: %w", label, err))
		}
	}

	return errors.Join(errs...)
}

func (c *Client) listLabels(ctx context.Context, prNumber int) ([]string, error) {
	opts := &github.ListOptions{PerPage: 100}
	var names []string
	for {
		labels, resp, err := c.client.Issues.ListLabelsByIssue(ctx, c.owner, c.repo, prNumber, opts)
		metrics.RecordGithubCall("list_labels", err)
		if err != nil {
			return nil, fmt.Errorf("list labels: %w", err)
		}
		for _, l := range labels {
			names = append(names, l.GetName())
		}
		if resp.NextPage == 0 {
			return names, nil
		}
		opts.Page = resp.NextPage
	}
}
