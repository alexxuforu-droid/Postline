package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

type RateTracker struct {
	mu      sync.Mutex
	retryAt time.Time
}

func (tracker *RateTracker) Observe(headers http.Header, now time.Time) {
	remaining, remainingErr := strconv.ParseFloat(headers.Get("X-Ratelimit-Remaining"), 64)
	reset, resetErr := strconv.ParseFloat(headers.Get("X-Ratelimit-Reset"), 64)
	if remainingErr != nil || resetErr != nil || reset < 0 {
		return
	}
	tracker.mu.Lock()
	defer tracker.mu.Unlock()
	if remaining > 0 {
		tracker.retryAt = time.Time{}
		return
	}
	tracker.retryAt = now.Add(time.Duration(reset * float64(time.Second)))
}

func (tracker *RateTracker) Delay(now time.Time) time.Duration {
	tracker.mu.Lock()
	defer tracker.mu.Unlock()
	if tracker.retryAt.IsZero() || !now.Before(tracker.retryAt) {
		return 0
	}
	return tracker.retryAt.Sub(now)
}

type RateLimitError struct {
	Message    string
	RetryAfter time.Duration
}

func (err *RateLimitError) Error() string {
	return err.Message
}

func httpRateLimitDelay(headers http.Header) time.Duration {
	if reset, err := strconv.ParseFloat(headers.Get("X-Ratelimit-Reset"), 64); err == nil && reset > 0 {
		return time.Duration(reset * float64(time.Second))
	}
	if retryAfter, err := strconv.ParseFloat(headers.Get("Retry-After"), 64); err == nil && retryAfter > 0 {
		return time.Duration(retryAfter * float64(time.Second))
	}
	return time.Minute
}

var rateLimitPattern = regexp.MustCompile(`(?i)try again in\s+(\d+)\s+(minute|second|hour)s?\b`)

func parseRateLimitDelay(message string) time.Duration {
	matches := rateLimitPattern.FindStringSubmatch(message)
	if len(matches) != 3 {
		return time.Minute
	}
	amount, err := strconv.Atoi(matches[1])
	if err != nil {
		return time.Minute
	}
	switch strings.ToLower(matches[2]) {
	case "hour":
		return time.Duration(amount) * time.Hour
	case "minute":
		return time.Duration(amount) * time.Minute
	default:
		return time.Duration(amount) * time.Second
	}
}

func parseSubmitResponse(body []byte) (string, error) {
	var response struct {
		JSON struct {
			Errors [][]string `json:"errors"`
			Data   struct {
				URL string `json:"url"`
			} `json:"data"`
		} `json:"json"`
	}
	if err := json.Unmarshal(body, &response); err != nil {
		return "", fmt.Errorf("Reddit returned an unreadable submission response: %w", err)
	}
	if len(response.JSON.Errors) > 0 {
		entry := response.JSON.Errors[0]
		code := "SUBMIT_ERROR"
		message := "Reddit rejected the post"
		if len(entry) > 0 && entry[0] != "" {
			code = entry[0]
		}
		if len(entry) > 1 && entry[1] != "" {
			message = entry[1]
		}
		if code == "RATELIMIT" {
			return "", &RateLimitError{Message: message, RetryAfter: parseRateLimitDelay(message)}
		}
		return "", errors.New(message)
	}
	if response.JSON.Data.URL == "" {
		return "", errors.New("Reddit returned no post URL; check your account before retrying")
	}
	return response.JSON.Data.URL, nil
}
