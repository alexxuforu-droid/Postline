package main

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

type posterFunc func(context.Context, Post) (string, error)

func (fn posterFunc) Submit(ctx context.Context, post Post) (string, error) {
	return fn(ctx, post)
}

func TestSchedulerPostsDueDraft(t *testing.T) {
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	store, err := OpenStore(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	series := makeTestSeries(t, now)
	series.Posts = series.Posts[:1]
	if err := store.AddSeries(series); err != nil {
		t.Fatal(err)
	}
	current := series.Posts[0].ScheduledAt
	calls := 0
	scheduler := NewScheduler(store, posterFunc(func(_ context.Context, post Post) (string, error) {
		calls++
		if post.ID != series.Posts[0].ID || post.Title != "First" || post.Subreddit != "golang" {
			t.Fatalf("submitted post = %#v", post)
		}
		return "https://reddit.com/r/golang/comments/abc/first/", nil
	}))
	scheduler.now = func() time.Time { return current }

	if err := scheduler.RunDue(context.Background()); err != nil {
		t.Fatalf("RunDue: %v", err)
	}
	if calls != 1 {
		t.Fatalf("submit calls = %d, want 1", calls)
	}
	post := store.Snapshot().Series[0].Posts[0]
	if post.Status != StatusPosted || post.RedditURL == "" {
		t.Fatalf("post = %#v", post)
	}
	if err := scheduler.RunDue(context.Background()); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatal("published post was submitted again")
	}
}

func TestSchedulerRateLimitReschedulesAndPausesWholeQueue(t *testing.T) {
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	store, err := OpenStore(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	series := makeTestSeries(t, now)
	if err := store.AddSeries(series); err != nil {
		t.Fatal(err)
	}
	current := series.Posts[0].ScheduledAt
	calls := 0
	scheduler := NewScheduler(store, posterFunc(func(context.Context, Post) (string, error) {
		calls++
		return "", &RateLimitError{Message: "try again in 9 minutes", RetryAfter: 9 * time.Minute}
	}))
	scheduler.now = func() time.Time { return current }

	if err := scheduler.RunDue(context.Background()); err != nil {
		t.Fatalf("RunDue: %v", err)
	}
	post := store.Snapshot().Series[0].Posts[0]
	if post.Status != StatusScheduled || !post.ScheduledAt.Equal(current.Add(9*time.Minute)) {
		t.Fatalf("rate-limited post = %#v", post)
	}
	if post.Error == "" {
		t.Fatal("rate-limited post has no status explanation")
	}

	current = current.Add(time.Minute)
	if err := scheduler.RunDue(context.Background()); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatal("another queued post ignored the Reddit backoff")
	}

	current = current.Add(8 * time.Minute)
	if err := scheduler.RunDue(context.Background()); err != nil {
		t.Fatalf("RunDue after backoff: %v", err)
	}
	if calls != 2 {
		t.Fatalf("submit calls after backoff = %d, want 2", calls)
	}
}

func TestSchedulerMarksUnknownFailureForManualRetry(t *testing.T) {
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	store, err := OpenStore(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	series := makeTestSeries(t, now)
	series.Posts = series.Posts[:1]
	if err := store.AddSeries(series); err != nil {
		t.Fatal(err)
	}
	calls := 0
	scheduler := NewScheduler(store, posterFunc(func(context.Context, Post) (string, error) {
		calls++
		return "", errors.New("connection lost")
	}))
	scheduler.now = func() time.Time { return series.Posts[0].ScheduledAt }

	if err := scheduler.RunDue(context.Background()); err != nil {
		t.Fatalf("RunDue: %v", err)
	}
	post := store.Snapshot().Series[0].Posts[0]
	if post.Status != StatusFailed || post.Error == "" {
		t.Fatalf("failed post = %#v", post)
	}
	if err := scheduler.RunDue(context.Background()); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatal("unknown submission result was automatically retried")
	}
}
