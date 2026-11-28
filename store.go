package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

type AppConfig struct {
	ClientID        string `json:"clientId"`
	ClientSecret    string `json:"clientSecret"`
	ContactUsername string `json:"contactUsername"`
	RedirectURI     string `json:"redirectUri"`
}

type Account struct {
	Username     string    `json:"username"`
	AccessToken  string    `json:"accessToken"`
	RefreshToken string    `json:"refreshToken"`
	ExpiresAt    time.Time `json:"expiresAt"`
}

type State struct {
	Version int        `json:"version"`
	Config  *AppConfig `json:"config,omitempty"`
	Account *Account   `json:"account,omitempty"`
	Series  []Series   `json:"series"`
}

type Store struct {
	mu    sync.Mutex
	path  string
	state State
}

func OpenStore(path string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, fmt.Errorf("create data directory: %w", err)
	}
	store := &Store{path: path, state: State{Version: 1, Series: []Series{}}}
	body, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		if err := store.saveLocked(); err != nil {
			return nil, err
		}
		return store, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read local state: %w", err)
	}
	if err := json.Unmarshal(body, &store.state); err != nil {
		return nil, fmt.Errorf("read local state: %w", err)
	}
	if store.state.Version != 1 {
		return nil, fmt.Errorf("unsupported local state version %d", store.state.Version)
	}
	if store.state.Series == nil {
		store.state.Series = []Series{}
	}
	recovered := false
	for seriesIndex := range store.state.Series {
		for postIndex := range store.state.Series[seriesIndex].Posts {
			post := &store.state.Series[seriesIndex].Posts[postIndex]
			if post.Status == StatusPosting {
				post.Status = StatusFailed
				post.Error = "The app stopped during submission. Check your Reddit account before retrying."
				recovered = true
			}
		}
	}
	if recovered {
		if err := store.saveLocked(); err != nil {
			return nil, err
		}
	}
	return store, nil
}

func (store *Store) Snapshot() State {
	store.mu.Lock()
	defer store.mu.Unlock()
	return cloneState(store.state)
}

func cloneState(state State) State {
	clone := State{Version: state.Version, Series: make([]Series, len(state.Series))}
	if state.Config != nil {
		config := *state.Config
		clone.Config = &config
	}
	if state.Account != nil {
		account := *state.Account
		clone.Account = &account
	}
	for i, series := range state.Series {
		clone.Series[i] = series
		clone.Series[i].Posts = make([]Post, len(series.Posts))
		for j, post := range series.Posts {
			clone.Series[i].Posts[j] = post
			if post.PostedAt != nil {
				postedAt := *post.PostedAt
				clone.Series[i].Posts[j].PostedAt = &postedAt
			}
		}
	}
	return clone
}

func (store *Store) update(change func(*State) error) error {
	store.mu.Lock()
	defer store.mu.Unlock()
	backup := cloneState(store.state)
	if err := change(&store.state); err != nil {
		return err
	}
	if err := store.saveLocked(); err != nil {
		store.state = backup
		return err
	}
	return nil
}

func (store *Store) saveLocked() error {
	body, err := json.MarshalIndent(store.state, "", "  ")
	if err != nil {
		return fmt.Errorf("encode local state: %w", err)
	}
	directory := filepath.Dir(store.path)
	temporary, err := os.CreateTemp(directory, ".state-*.json")
	if err != nil {
		return fmt.Errorf("create temporary state: %w", err)
	}
	temporaryPath := temporary.Name()
	defer os.Remove(temporaryPath)
	if err := temporary.Chmod(0600); err != nil {
		temporary.Close()
		return fmt.Errorf("protect local state: %w", err)
	}
	if _, err := temporary.Write(body); err != nil {
		temporary.Close()
		return fmt.Errorf("write local state: %w", err)
	}
	if err := temporary.Sync(); err != nil {
		temporary.Close()
		return fmt.Errorf("sync local state: %w", err)
	}
	if err := temporary.Close(); err != nil {
		return fmt.Errorf("close local state: %w", err)
	}
	if err := os.Rename(temporaryPath, store.path); err != nil {
		return fmt.Errorf("replace local state: %w", err)
	}
	return nil
}

func (store *Store) AddSeries(series Series) error {
	return store.update(func(state *State) error {
		state.Series = append(state.Series, series)
		return nil
	})
}

func (store *Store) SaveConfig(config AppConfig) error {
	return store.update(func(state *State) error {
		state.Config = &config
		return nil
	})
}

func (store *Store) SaveAccount(account Account) error {
	return store.update(func(state *State) error {
		state.Account = &account
		return nil
	})
}

func (store *Store) ClearAccount() error {
	return store.update(func(state *State) error {
		state.Account = nil
		return nil
	})
}

func (store *Store) ClaimNextDue(now time.Time) (Post, bool, error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	seriesIndex, postIndex := -1, -1
	for i := range store.state.Series {
		for j := range store.state.Series[i].Posts {
			post := &store.state.Series[i].Posts[j]
			if post.Status != StatusScheduled || post.ScheduledAt.After(now) {
				continue
			}
			if postIndex == -1 || post.ScheduledAt.Before(store.state.Series[seriesIndex].Posts[postIndex].ScheduledAt) {
				seriesIndex, postIndex = i, j
			}
		}
	}
	if postIndex == -1 {
		return Post{}, false, nil
	}
	backup := cloneState(store.state)
	post := &store.state.Series[seriesIndex].Posts[postIndex]
	post.Status = StatusPosting
	post.Attempts++
	post.Error = ""
	if err := store.saveLocked(); err != nil {
		store.state = backup
		return Post{}, false, err
	}
	return *post, true, nil
}

func (store *Store) CompletePost(id, redditURL string, now time.Time) error {
	return store.update(func(state *State) error {
		post := findPost(state, id)
		if post == nil || post.Status != StatusPosting {
			return errors.New("post is no longer being submitted")
		}
		post.Status = StatusPosted
		post.RedditURL = redditURL
		post.PostedAt = &now
		post.Error = ""
		post.Title, post.Text, post.URL = "", "", ""
		return nil
	})
}

func (store *Store) FailPost(id, message string) error {
	return store.update(func(state *State) error {
		post := findPost(state, id)
		if post == nil || post.Status != StatusPosting {
			return errors.New("post is no longer being submitted")
		}
		post.Status = StatusFailed
		post.Error = message
		return nil
	})
}

func (store *Store) ReschedulePost(id string, at time.Time, message string) error {
	return store.update(func(state *State) error {
		post := findPost(state, id)
		if post == nil || post.Status != StatusPosting {
			return errors.New("post is no longer being submitted")
		}
		post.Status = StatusScheduled
		post.ScheduledAt = at
		post.Error = message
		return nil
	})
}

func (store *Store) RetryPost(id string, at time.Time) error {
	return store.update(func(state *State) error {
		post := findPost(state, id)
		if post == nil || post.Status != StatusFailed {
			return errors.New("only a failed post can be retried")
		}
		if post.Title == "" {
			return errors.New("the draft content is no longer available")
		}
		post.Status = StatusScheduled
		post.ScheduledAt = at
		post.Error = ""
		return nil
	})
}

func (store *Store) CancelSeries(id string) error {
	return store.update(func(state *State) error {
		for i := range state.Series {
			if state.Series[i].ID != id {
				continue
			}
			for j := range state.Series[i].Posts {
				post := &state.Series[i].Posts[j]
				if post.Status == StatusScheduled {
					post.Status = StatusCancelled
					post.Title, post.Text, post.URL = "", "", ""
					post.Error = ""
				}
			}
			return nil
		}
		return errors.New("series not found")
	})
}

func findPost(state *State, id string) *Post {
	for i := range state.Series {
		for j := range state.Series[i].Posts {
			if state.Series[i].Posts[j].ID == id {
				return &state.Series[i].Posts[j]
			}
		}
	}
	return nil
}
