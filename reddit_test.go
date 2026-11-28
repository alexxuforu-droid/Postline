package main

import (
	"errors"
	"net/http"
	"testing"
	"time"
)

func TestRateTrackerUsesRedditHeaders(t *testing.T) {
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	var tracker RateTracker
	headers := make(http.Header)
	headers.Set("X-Ratelimit-Remaining", "0")
	headers.Set("X-Ratelimit-Reset", "60")
	tracker.Observe(headers, now)

	if got := tracker.Delay(now.Add(10 * time.Second)); got != 50*time.Second {
		t.Fatalf("delay = %v, want 50s", got)
	}
	if got := tracker.Delay(now.Add(61 * time.Second)); got != 0 {
		t.Fatalf("delay after reset = %v, want 0", got)
	}
}

func TestRateTrackerIgnoresMalformedHeaders(t *testing.T) {
	now := time.Now()
	var tracker RateTracker
	headers := make(http.Header)
	headers.Set("X-Ratelimit-Remaining", "zero")
	headers.Set("X-Ratelimit-Reset", "soon")
	tracker.Observe(headers, now)
	if got := tracker.Delay(now); got != 0 {
		t.Fatalf("delay = %v, want 0", got)
	}
}

func TestHTTPRateLimitDelayUsesRetryAfterAndResetHeaders(t *testing.T) {
	headers := make(http.Header)
	headers.Set("Retry-After", "120")
	if got := httpRateLimitDelay(headers); got != 2*time.Minute {
		t.Fatalf("Retry-After delay = %v, want 2m", got)
	}
	headers.Set("X-Ratelimit-Reset", "45")
	if got := httpRateLimitDelay(headers); got != 45*time.Second {
		t.Fatalf("reset delay = %v, want 45s", got)
	}
	if got := httpRateLimitDelay(make(http.Header)); got != time.Minute {
		t.Fatalf("fallback delay = %v, want 1m", got)
	}
}

func TestParseSubmitResponseReturnsRedditURL(t *testing.T) {
	body := []byte(`{"json":{"errors":[],"data":{"url":"https://www.reddit.com/r/golang/comments/abc123/example/","id":"abc123","name":"t3_abc123"}}}`)
	got, err := parseSubmitResponse(body)
	if err != nil {
		t.Fatalf("parseSubmitResponse returned an error: %v", err)
	}
	if got != "https://www.reddit.com/r/golang/comments/abc123/example/" {
		t.Fatalf("URL = %q", got)
	}
}

func TestParseSubmitResponseReadsRateLimitDelay(t *testing.T) {
	body := []byte(`{"json":{"errors":[["RATELIMIT","you are doing that too much. try again in 9 minutes.","ratelimit"]]}}`)
	_, err := parseSubmitResponse(body)
	var rateErr *RateLimitError
	if !errors.As(err, &rateErr) {
		t.Fatalf("error = %T %v, want RateLimitError", err, err)
	}
	if rateErr.RetryAfter != 9*time.Minute {
		t.Fatalf("retry after = %v, want 9m", rateErr.RetryAfter)
	}
}

func TestParseRateLimitDelayHandlesUnitsAndFallback(t *testing.T) {
	tests := []struct {
		message string
		want    time.Duration
	}{
		{"try again in 1 minute.", time.Minute},
		{"try again in 30 seconds.", 30 * time.Second},
		{"try again in 2 hours.", 2 * time.Hour},
		{"please slow down.", time.Minute},
	}
	for _, tt := range tests {
		if got := parseRateLimitDelay(tt.message); got != tt.want {
			t.Errorf("parseRateLimitDelay(%q) = %v, want %v", tt.message, got, tt.want)
		}
	}
}

func TestParseSubmitResponseRejectsOtherRedditErrors(t *testing.T) {
	body := []byte(`{"json":{"errors":[["SUBREDDIT_NOTALLOWED","you aren't allowed to post there.","sr"]]}}`)
	_, err := parseSubmitResponse(body)
	if err == nil || err.Error() != "you aren't allowed to post there." {
		t.Fatalf("error = %v", err)
	}
	var rateErr *RateLimitError
	if errors.As(err, &rateErr) {
		t.Fatal("ordinary submission error was misclassified as a rate limit")
	}
}
