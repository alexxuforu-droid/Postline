package main

import (
	"strings"
	"testing"
	"time"
)

func TestNewSeriesSchedulesUniqueDrafts(t *testing.T) {
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	start := now.Add(30 * time.Minute)
	series, err := NewSeries(SeriesInput{
		Subreddit:       "golang",
		StartAt:         start,
		IntervalMinutes: 90,
		RulesConfirmed:  true,
		Posts: []DraftInput{
			{Title: "First post", Text: "First body"},
			{Title: "Second post", URL: "https://go.dev/blog/"},
		},
	}, now)
	if err != nil {
		t.Fatalf("NewSeries returned an error: %v", err)
	}
	if series.ID == "" {
		t.Fatal("series ID is empty")
	}
	if len(series.Posts) != 2 {
		t.Fatalf("got %d posts, want 2", len(series.Posts))
	}
	if got := series.Posts[0].ScheduledAt; !got.Equal(start) {
		t.Fatalf("first post scheduled for %v, want %v", got, start)
	}
	if got := series.Posts[1].ScheduledAt; !got.Equal(start.Add(90 * time.Minute)) {
		t.Fatalf("second post scheduled for %v, want %v", got, start.Add(90*time.Minute))
	}
	if series.Posts[0].ID == series.Posts[1].ID || series.Posts[0].ID == "" {
		t.Fatal("post IDs must be non-empty and unique")
	}
	for _, post := range series.Posts {
		if post.Status != StatusScheduled {
			t.Fatalf("post status = %q, want %q", post.Status, StatusScheduled)
		}
	}
	if series.Posts[1].Title != "Second post" || series.Posts[1].URL != "https://go.dev/blog/" {
		t.Fatal("NewSeries changed the user's draft content")
	}
}

func TestNewSeriesRejectsInvalidInput(t *testing.T) {
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	valid := SeriesInput{
		Subreddit:       "golang",
		StartAt:         now.Add(time.Hour),
		IntervalMinutes: 0,
		RulesConfirmed:  true,
		Posts:           []DraftInput{{Title: "A useful question", Text: "Details"}},
	}

	tests := []struct {
		name   string
		mutate func(*SeriesInput)
		want   string
	}{
		{"empty subreddit", func(in *SeriesInput) { in.Subreddit = "" }, "subreddit"},
		{"subreddit with path", func(in *SeriesInput) { in.Subreddit = "r/golang" }, "subreddit"},
		{"subreddit with spaces", func(in *SeriesInput) { in.Subreddit = "go lang" }, "subreddit"},
		{"past start", func(in *SeriesInput) { in.StartAt = now }, "future"},
		{"negative interval", func(in *SeriesInput) { in.IntervalMinutes = -1 }, "interval"},
		{"rules not reviewed", func(in *SeriesInput) { in.RulesConfirmed = false }, "rules"},
		{"no posts", func(in *SeriesInput) { in.Posts = nil }, "at least one"},
		{"empty title", func(in *SeriesInput) { in.Posts[0].Title = " \n" }, "title"},
		{"long title", func(in *SeriesInput) { in.Posts[0].Title = strings.Repeat("x", 301) }, "300"},
		{"long body", func(in *SeriesInput) { in.Posts[0].Text = strings.Repeat("x", 40001) }, "40000"},
		{"body and link", func(in *SeriesInput) { in.Posts[0].URL = "https://go.dev" }, "either"},
		{"unsafe link", func(in *SeriesInput) { in.Posts[0].Text = ""; in.Posts[0].URL = "javascript:alert(1)" }, "http"},
		{"relative link", func(in *SeriesInput) { in.Posts[0].Text = ""; in.Posts[0].URL = "/blog" }, "http"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			input := valid
			input.Posts = append([]DraftInput(nil), valid.Posts...)
			tt.mutate(&input)
			_, err := NewSeries(input, now)
			if err == nil || !strings.Contains(strings.ToLower(err.Error()), strings.ToLower(tt.want)) {
				t.Fatalf("error = %v, want an error containing %q", err, tt.want)
			}
		})
	}
}

func TestNewSeriesRejectsDuplicateDraftsAndLargeSeries(t *testing.T) {
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	input := SeriesInput{
		Subreddit:      "golang",
		StartAt:        now.Add(time.Hour),
		RulesConfirmed: true,
		Posts: []DraftInput{
			{Title: "Same title", Text: "Same body"},
			{Title: "same   title", Text: "same body"},
		},
	}
	if _, err := NewSeries(input, now); err == nil || !strings.Contains(err.Error(), "unique") {
		t.Fatalf("duplicate draft error = %v, want unique-content error", err)
	}

	input.Posts = make([]DraftInput, 26)
	for i := range input.Posts {
		input.Posts[i].Title = strings.Repeat("x", i+1)
	}
	if _, err := NewSeries(input, now); err == nil || !strings.Contains(err.Error(), "25") {
		t.Fatalf("large series error = %v, want 25-post limit", err)
	}
}
