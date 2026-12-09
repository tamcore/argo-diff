package github

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/google/go-github/v88/github"
)

func TestPlanLabels(t *testing.T) {
	opts := LabelOptions{ClusterPrefix: "cluster-", NoChangesLabel: "no-changes"}
	tests := []struct {
		name       string
		current    []string
		desired    []string
		wantAdd    []string
		wantRemove []string
	}{
		{
			name:    "adds missing labels",
			current: []string{"bug"},
			desired: []string{"cluster-home", "cluster-foo"},
			wantAdd: []string{"cluster-home", "cluster-foo"},
		},
		{
			name:       "removes stale managed labels only",
			current:    []string{"bug", "cluster-old", "no-changes", "cluster-home"},
			desired:    []string{"cluster-home"},
			wantRemove: []string{"cluster-old", "no-changes"},
		},
		{
			name:    "matches case-insensitively",
			current: []string{"Cluster-Home"},
			desired: []string{"cluster-home"},
		},
		{
			name:    "deduplicates desired",
			desired: []string{"cluster-a", "cluster-a"},
			wantAdd: []string{"cluster-a"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			add, remove := planLabels(tt.current, tt.desired, opts)
			if !slices.Equal(add, tt.wantAdd) {
				t.Errorf("add = %v, want %v", add, tt.wantAdd)
			}
			if !slices.Equal(remove, tt.wantRemove) {
				t.Errorf("remove = %v, want %v", remove, tt.wantRemove)
			}
		})
	}
}

func TestPlanLabelsFoldsUnicodeCase(t *testing.T) {
	_, remove := planLabels([]string{"ς-old"}, nil, LabelOptions{ClusterPrefix: "Σ-"})
	if want := []string{"ς-old"}; !slices.Equal(remove, want) {
		t.Errorf("remove = %v, want %v", remove, want)
	}
}

func TestPlanLabelsKeepsDotlessIDistinct(t *testing.T) {
	_, remove := planLabels([]string{"cı-prod"}, nil, LabelOptions{ClusterPrefix: "ci-"})
	if len(remove) != 0 {
		t.Errorf("remove = %v, want none", remove)
	}
}

func TestPlanLabelsDisabledFeatureLeavesLabels(t *testing.T) {
	add, remove := planLabels([]string{"cluster-x", "no-changes"}, nil, LabelOptions{NoChangesLabel: "other"})
	if len(add) != 0 || len(remove) != 0 {
		t.Errorf("add = %v, remove = %v, want none", add, remove)
	}
}

func TestDesired(t *testing.T) {
	opts := LabelOptions{ClusterPrefix: "cluster-", NoChangesLabel: "no-changes"}
	long := strings.Repeat("x", MaxLabelLength)
	got := opts.desired([]string{"home", long}, true)
	want := []string{"cluster-home", "no-changes"}
	if !slices.Equal(got, want) {
		t.Errorf("desired = %v, want %v", got, want)
	}
	if got := opts.desired(nil, false); len(got) != 0 {
		t.Errorf("desired = %v, want none", got)
	}
}

func TestLabelOptionsValidate(t *testing.T) {
	tests := []struct {
		name    string
		opts    LabelOptions
		wantErr bool
	}{
		{name: "disabled", opts: LabelOptions{}},
		{name: "valid", opts: LabelOptions{ClusterPrefix: "cluster-", NoChangesLabel: "no-changes"}},
		{name: "prefix whitespace", opts: LabelOptions{ClusterPrefix: " cluster-"}, wantErr: true},
		{name: "prefix too long", opts: LabelOptions{ClusterPrefix: strings.Repeat("x", MaxLabelLength)}, wantErr: true},
		{name: "label too long", opts: LabelOptions{NoChangesLabel: strings.Repeat("x", MaxLabelLength+1)}, wantErr: true},
		{name: "label whitespace only", opts: LabelOptions{NoChangesLabel: " "}, wantErr: true},
		{name: "multibyte label within limit", opts: LabelOptions{NoChangesLabel: strings.Repeat("é", MaxLabelLength)}},
		{name: "label with NUL", opts: LabelOptions{NoChangesLabel: "no\x00changes"}, wantErr: true},
		{name: "prefix with newline", opts: LabelOptions{ClusterPrefix: "a\nb-"}, wantErr: true},
		{name: "dot label", opts: LabelOptions{NoChangesLabel: "."}, wantErr: true},
		{name: "dot-dot label", opts: LabelOptions{NoChangesLabel: ".."}, wantErr: true},
		{name: "kelvin prefix collides with label", opts: LabelOptions{ClusterPrefix: "\u212A-", NoChangesLabel: "K-prod"}, wantErr: true},
		{name: "label collides with prefix", opts: LabelOptions{ClusterPrefix: "cluster-", NoChangesLabel: "Cluster-none"}, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := tt.opts.Validate(); (err != nil) != tt.wantErr {
				t.Errorf("Validate() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestSyncLabels(t *testing.T) {
	var mu sync.Mutex
	var added, removed []string
	mux := http.NewServeMux()
	mux.HandleFunc("GET /repos/o/r/issues/1/labels", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`[{"name":"bug"},{"name":"cluster-old"},{"name":"cluster-gone"},{"name":"cluster-home"},{"name":"cluster-a#b"}]`))
	})
	mux.HandleFunc("POST /repos/o/r/issues/1/labels", func(w http.ResponseWriter, r *http.Request) {
		var body []string
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		added = append(added, body...)
		mu.Unlock()
		_, _ = w.Write([]byte(`[]`))
	})
	mux.HandleFunc("DELETE /repos/o/r/issues/1/labels/{name}", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		removed = append(removed, r.PathValue("name"))
		mu.Unlock()
		if r.PathValue("name") == "cluster-gone" {
			http.Error(w, `{"message":"Label does not exist"}`, http.StatusNotFound)
			return
		}
		_, _ = w.Write([]byte(`[]`))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	c := newTestClient(t, srv.URL)
	opts := LabelOptions{ClusterPrefix: "cluster-", NoChangesLabel: "no-changes"}

	if err := c.SyncLabels(context.Background(), 1, opts, []string{"home", "foo"}, false); err != nil {
		t.Fatalf("SyncLabels() error = %v", err)
	}
	if want := []string{"cluster-foo"}; !slices.Equal(added, want) {
		t.Errorf("added = %v, want %v", added, want)
	}
	if want := []string{"cluster-old", "cluster-gone", "cluster-a#b"}; !slices.Equal(removed, want) {
		t.Errorf("removed = %v, want %v", removed, want)
	}
}

func TestSyncLabelsDisabledMakesNoCalls(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
	}))
	defer srv.Close()

	if err := newTestClient(t, srv.URL).SyncLabels(context.Background(), 1, LabelOptions{}, []string{"home"}, true); err != nil {
		t.Fatalf("SyncLabels() error = %v", err)
	}
}

func newTestClient(t *testing.T, url string) *Client {
	t.Helper()
	base := url + "/"
	gh, err := github.NewClient(github.WithURLs(&base, &base))
	if err != nil {
		t.Fatalf("create client: %v", err)
	}
	return &Client{client: gh, owner: "o", repo: "r"}
}

func TestSyncLabelsRemovesEvenIfAddFails(t *testing.T) {
	var removed []string
	mux := http.NewServeMux()
	mux.HandleFunc("GET /repos/o/r/issues/1/labels", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`[{"name":"no-changes"}]`))
	})
	mux.HandleFunc("POST /repos/o/r/issues/1/labels", func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, `{"message":"Validation Failed"}`, http.StatusUnprocessableEntity)
	})
	mux.HandleFunc("DELETE /repos/o/r/issues/1/labels/{name}", func(w http.ResponseWriter, r *http.Request) {
		removed = append(removed, r.PathValue("name"))
		_, _ = w.Write([]byte(`[]`))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	opts := LabelOptions{ClusterPrefix: "cluster-", NoChangesLabel: "no-changes"}
	if err := newTestClient(t, srv.URL).SyncLabels(context.Background(), 1, opts, []string{"prod"}, false); err == nil {
		t.Fatal("SyncLabels() error = nil, want add failure")
	}
	if want := []string{"no-changes"}; !slices.Equal(removed, want) {
		t.Errorf("removed = %v, want %v", removed, want)
	}
}
