package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func makeTestSeries(t *testing.T, now time.Time) Series {
	t.Helper()
	series, err := NewSeries(SeriesInput{
		Subreddit:       "golang",
		StartAt:         now.Add(time.Hour),
		IntervalMinutes: 10,
		RulesConfirmed:  true,
		Posts: []DraftInput{
			{Title: "First", Text: "First body"},
			{Title: "Second", Text: "Second body"},
		},
	}, now)
	if err != nil {
		t.Fatalf("make series: %v", err)
	}
	return series
}

func TestStorePersistsSeriesAndCredentials(t *testing.T) {
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	path := filepath.Join(t.TempDir(), "nested", "state.json")
	store, err := OpenStore(path)
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	series := makeTestSeries(t, now)
	if err := store.AddSeries(series); err != nil {
		t.Fatalf("AddSeries: %v", err)
	}
	config := AppConfig{ClientID: "client-id", ClientSecret: "client-secret", ContactUsername: "testuser", RedirectURI: "http://127.0.0.1/callback"}
	if err := store.SaveConfig(config); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}
	account := Account{Username: "testuser", AccessToken: "access", RefreshToken: "refresh", ExpiresAt: now.Add(time.Hour)}
	if err := store.SaveAccount(account); err != nil {
		t.Fatalf("SaveAccount: %v", err)
	}

	reopened, err := OpenStore(path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	state := reopened.Snapshot()
	if len(state.Series) != 1 || state.Series[0].Posts[0].Title != "First" {
		t.Fatalf("persisted series = %#v", state.Series)
	}
	if state.Config == nil || state.Config.ClientSecret != "client-secret" {
		t.Fatal("client configuration was not persisted")
	}
	if state.Account == nil || state.Account.RefreshToken != "refresh" {
		t.Fatal("account credentials were not persisted")
	}

	state.Series[0].Posts[0].Title = "changed outside"
	if reopened.Snapshot().Series[0].Posts[0].Title != "First" {
		t.Fatal("Snapshot exposed mutable store memory")
	}
}

func TestStoreClaimsOnlyDuePostsAndCompletesWithoutRetainingContent(t *testing.T) {
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	store, err := OpenStore(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	series := makeTestSeries(t, now)
	if err := store.AddSeries(series); err != nil {
		t.Fatal(err)
	}

	if _, ok, err := store.ClaimNextDue(now); err != nil || ok {
		t.Fatalf("future claim: ok=%v err=%v", ok, err)
	}
	dueAt := series.Posts[0].ScheduledAt
	claimed, ok, err := store.ClaimNextDue(dueAt)
	if err != nil || !ok {
		t.Fatalf("due claim: ok=%v err=%v", ok, err)
	}
	if claimed.ID != series.Posts[0].ID || claimed.Status != StatusPosting || claimed.Attempts != 1 {
		t.Fatalf("claimed post = %#v", claimed)
	}
	if _, ok, err := store.ClaimNextDue(dueAt); err != nil || ok {
		t.Fatalf("claimed post could be claimed twice: ok=%v err=%v", ok, err)
	}

	if err := store.CompletePost(claimed.ID, "https://reddit.com/r/golang/comments/abc/first/", dueAt.Add(time.Second)); err != nil {
		t.Fatalf("CompletePost: %v", err)
	}
	state := store.Snapshot()
	post := state.Series[0].Posts[0]
	if post.Status != StatusPosted || post.RedditURL == "" || post.PostedAt == nil {
		t.Fatalf("completed post = %#v", post)
	}
	if post.Title != "" || post.Text != "" || post.URL != "" {
		t.Fatal("published draft content was retained")
	}
}

func TestStoreRecoversInterruptedSubmissionAsFailed(t *testing.T) {
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	path := filepath.Join(t.TempDir(), "state.json")
	store, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	series := makeTestSeries(t, now)
	series.Posts = series.Posts[:1]
	if err := store.AddSeries(series); err != nil {
		t.Fatal(err)
	}
	claimed, ok, err := store.ClaimNextDue(series.Posts[0].ScheduledAt)
	if err != nil || !ok {
		t.Fatalf("claim: ok=%v err=%v", ok, err)
	}

	reopened, err := OpenStore(path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	post := reopened.Snapshot().Series[0].Posts[0]
	if post.Status != StatusFailed || post.ID != claimed.ID {
		t.Fatalf("recovered post = %#v", post)
	}
	if post.Error == "" {
		t.Fatal("recovered post has no explanation")
	}
	if _, ok, err := reopened.ClaimNextDue(series.Posts[0].ScheduledAt.Add(time.Hour)); err != nil || ok {
		t.Fatal("interrupted submission was automatically retried")
	}
}

func TestStoreDoesNotRewriteWhenNoPostIsDue(t *testing.T) {
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	path := filepath.Join(t.TempDir(), "state.json")
	store, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	series := makeTestSeries(t, now)
	if err := store.AddSeries(series); err != nil {
		t.Fatal(err)
	}
	old := time.Date(2001, 2, 3, 4, 5, 6, 0, time.UTC)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := store.ClaimNextDue(now); err != nil || ok {
		t.Fatalf("future claim: ok=%v err=%v", ok, err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !info.ModTime().Equal(old) {
		t.Fatalf("state was rewritten with no due post: mod time = %v", info.ModTime())
	}
}

func TestStoreCancelAndConfirmedRetry(t *testing.T) {
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	store, err := OpenStore(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	series := makeTestSeries(t, now)
	if err := store.AddSeries(series); err != nil {
		t.Fatal(err)
	}
	if err := store.CancelSeries(series.ID); err != nil {
		t.Fatalf("CancelSeries: %v", err)
	}
	for _, post := range store.Snapshot().Series[0].Posts {
		if post.Status != StatusCancelled {
			t.Fatalf("cancelled series contains %q post", post.Status)
		}
	}
	if err := store.RetryPost(series.Posts[0].ID, now); err == nil {
		t.Fatal("cancelled post was retried")
	}

	retryStore, err := OpenStore(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	retrySeries := makeTestSeries(t, now)
	if err := retryStore.AddSeries(retrySeries); err != nil {
		t.Fatal(err)
	}
	claimed, ok, err := retryStore.ClaimNextDue(retrySeries.Posts[0].ScheduledAt)
	if err != nil || !ok {
		t.Fatalf("claim for failure: ok=%v err=%v", ok, err)
	}
	if err := retryStore.FailPost(claimed.ID, "network result unknown"); err != nil {
		t.Fatalf("FailPost: %v", err)
	}
	if err := retryStore.RetryPost(claimed.ID, now.Add(time.Minute)); err != nil {
		t.Fatalf("RetryPost: %v", err)
	}
	post := retryStore.Snapshot().Series[0].Posts[0]
	if post.Status != StatusScheduled || !post.ScheduledAt.Equal(now.Add(time.Minute)) || post.Error != "" {
		t.Fatalf("retried post = %#v", post)
	}
}
