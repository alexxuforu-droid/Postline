package main

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"
)

type Poster interface {
	Submit(context.Context, Post) (string, error)
}

type Scheduler struct {
	store   *Store
	poster  Poster
	now     func() time.Time
	mu      sync.Mutex
	retryAt time.Time
}

func NewScheduler(store *Store, poster Poster) *Scheduler {
	return &Scheduler{store: store, poster: poster, now: time.Now}
}

func (scheduler *Scheduler) RunDue(ctx context.Context) error {
	scheduler.mu.Lock()
	defer scheduler.mu.Unlock()
	now := scheduler.now()
	if now.Before(scheduler.retryAt) {
		return nil
	}
	post, ok, err := scheduler.store.ClaimNextDue(now)
	if err != nil || !ok {
		return err
	}
	redditURL, submitErr := scheduler.poster.Submit(ctx, post)
	if submitErr == nil {
		return scheduler.store.CompletePost(post.ID, redditURL, scheduler.now())
	}
	var rateLimit *RateLimitError
	if errors.As(submitErr, &rateLimit) {
		delay := rateLimit.RetryAfter
		if delay <= 0 {
			delay = time.Minute
		}
		retryAt := now.Add(delay)
		scheduler.retryAt = retryAt
		if err := scheduler.store.ReschedulePost(post.ID, retryAt, "Reddit asked for a pause: "+rateLimit.Message); err != nil {
			return err
		}
		return nil
	}
	message := fmt.Sprintf("The post was not confirmed: %v. Check your Reddit account before retrying.", submitErr)
	if err := scheduler.store.FailPost(post.ID, message); err != nil {
		return err
	}
	return nil
}
