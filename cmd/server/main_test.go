package main

import (
	"context"
	"testing"
	"time"
)

func TestWithGitHubTimeout(t *testing.T) {
	t.Run("keeps longer job deadline", func(t *testing.T) {
		jobDeadline := time.Now().Add(time.Hour)
		ctx, cancel := context.WithDeadline(context.Background(), jobDeadline)
		defer cancel()

		_ = withGitHubTimeout(ctx, func(ctx context.Context) error {
			if got, _ := ctx.Deadline(); !got.Equal(jobDeadline) {
				t.Errorf("deadline = %v, want %v", got, jobDeadline)
			}
			return nil
		})
	})

	t.Run("grace period after expired job deadline", func(t *testing.T) {
		ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
		defer cancel()

		_ = withGitHubTimeout(ctx, func(ctx context.Context) error {
			if err := ctx.Err(); err != nil {
				t.Errorf("ctx.Err() = %v, want nil", err)
			}
			if got, _ := ctx.Deadline(); time.Until(got) < githubWriteTimeout-time.Second {
				t.Errorf("deadline in %v, want about %v", time.Until(got), githubWriteTimeout)
			}
			return nil
		})
	})
}
