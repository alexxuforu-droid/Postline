package main

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

type PostStatus string

const (
	StatusScheduled PostStatus = "scheduled"
	StatusPosting   PostStatus = "posting"
	StatusPosted    PostStatus = "posted"
	StatusFailed    PostStatus = "failed"
	StatusCancelled PostStatus = "cancelled"

	maxPostsPerSeries  = 25
	maxIntervalMinutes = 525600
)

var subredditPattern = regexp.MustCompile(`^[A-Za-z0-9_]{2,21}$`)

type DraftInput struct {
	Title string `json:"title"`
	Text  string `json:"text"`
	URL   string `json:"url"`
}

type SeriesInput struct {
	Subreddit       string       `json:"subreddit"`
	StartAt         time.Time    `json:"startAt"`
	IntervalMinutes int          `json:"intervalMinutes"`
	RulesConfirmed  bool         `json:"rulesConfirmed"`
	Posts           []DraftInput `json:"posts"`
}

type Post struct {
	ID          string     `json:"id"`
	Subreddit   string     `json:"subreddit"`
	Title       string     `json:"title,omitempty"`
	Text        string     `json:"text,omitempty"`
	URL         string     `json:"url,omitempty"`
	ScheduledAt time.Time  `json:"scheduledAt"`
	Status      PostStatus `json:"status"`
	RedditURL   string     `json:"redditUrl,omitempty"`
	Error       string     `json:"error,omitempty"`
	PostedAt    *time.Time `json:"postedAt,omitempty"`
	Attempts    int        `json:"attempts"`
}

type Series struct {
	ID        string    `json:"id"`
	Subreddit string    `json:"subreddit"`
	CreatedAt time.Time `json:"createdAt"`
	Posts     []Post    `json:"posts"`
}

func NewSeries(input SeriesInput, now time.Time) (Series, error) {
	if !subredditPattern.MatchString(input.Subreddit) {
		return Series{}, errors.New("enter a subreddit name without r/ or spaces")
	}
	if !input.StartAt.After(now) {
		return Series{}, errors.New("the first post must start in the future")
	}
	if input.IntervalMinutes < 0 || input.IntervalMinutes > maxIntervalMinutes {
		return Series{}, fmt.Errorf("interval must be between 0 and %d minutes", maxIntervalMinutes)
	}
	if !input.RulesConfirmed {
		return Series{}, errors.New("review and confirm the subreddit rules first")
	}
	if len(input.Posts) == 0 {
		return Series{}, errors.New("add at least one post")
	}
	if len(input.Posts) > maxPostsPerSeries {
		return Series{}, fmt.Errorf("a series can contain at most %d posts", maxPostsPerSeries)
	}

	seen := make(map[string]struct{}, len(input.Posts))
	series := Series{ID: newID(), Subreddit: input.Subreddit, CreatedAt: now, Posts: make([]Post, len(input.Posts))}
	interval := time.Duration(input.IntervalMinutes) * time.Minute
	for i, draft := range input.Posts {
		if strings.TrimSpace(draft.Title) == "" {
			return Series{}, fmt.Errorf("post %d needs a title", i+1)
		}
		if utf8.RuneCountInString(draft.Title) > 300 {
			return Series{}, fmt.Errorf("post %d title must be at most 300 characters", i+1)
		}
		if utf8.RuneCountInString(draft.Text) > 40000 {
			return Series{}, fmt.Errorf("post %d text must be at most 40000 characters", i+1)
		}
		if draft.Text != "" && draft.URL != "" {
			return Series{}, fmt.Errorf("post %d must contain either text or a link, not both", i+1)
		}
		if draft.URL != "" {
			parsed, err := url.ParseRequestURI(draft.URL)
			if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
				return Series{}, fmt.Errorf("post %d link must be a complete http or https URL", i+1)
			}
		}
		key := comparisonKey(draft)
		if _, exists := seen[key]; exists {
			return Series{}, fmt.Errorf("post %d is a duplicate; every draft must be unique", i+1)
		}
		seen[key] = struct{}{}
		series.Posts[i] = Post{
			ID:          newID(),
			Subreddit:   input.Subreddit,
			Title:       draft.Title,
			Text:        draft.Text,
			URL:         draft.URL,
			ScheduledAt: input.StartAt.Add(time.Duration(i) * interval),
			Status:      StatusScheduled,
		}
	}
	return series, nil
}

func comparisonKey(draft DraftInput) string {
	normalize := func(value string) string {
		return strings.ToLower(strings.Join(strings.Fields(value), " "))
	}
	return normalize(draft.Title) + "\x00" + normalize(draft.Text) + "\x00" + strings.TrimSpace(draft.URL)
}

func newID() string {
	var value [16]byte
	if _, err := rand.Read(value[:]); err != nil {
		panic("crypto/rand unavailable: " + err.Error())
	}
	return hex.EncodeToString(value[:])
}
