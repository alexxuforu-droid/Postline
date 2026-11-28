package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"testing"
	"time"
)

func configuredStore(t *testing.T) *Store {
	t.Helper()
	store, err := OpenStore(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SaveConfig(AppConfig{
		ClientID:        "client-id",
		ClientSecret:    "client-secret",
		ContactUsername: "testuser",
		RedirectURI:     "http://127.0.0.1:4142/api/auth/reddit/callback",
	}); err != nil {
		t.Fatal(err)
	}
	return store
}

func TestAuthorizationURLUsesPermanentMinimalScopes(t *testing.T) {
	client := NewRedditClient(configuredStore(t))
	rawURL, err := client.AuthorizationURL("random-state")
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := url.Parse(rawURL)
	if err != nil {
		t.Fatal(err)
	}
	query := parsed.Query()
	if query.Get("client_id") != "client-id" || query.Get("state") != "random-state" || query.Get("response_type") != "code" {
		t.Fatalf("authorization URL = %s", rawURL)
	}
	if query.Get("duration") != "permanent" || query.Get("scope") != "identity read submit" {
		t.Fatalf("authorization query = %v", query)
	}
	if query.Get("redirect_uri") != "http://127.0.0.1:4142/api/auth/reddit/callback" {
		t.Fatalf("redirect URI = %q", query.Get("redirect_uri"))
	}
}

func TestRedditClientExchangesCodeAndStoresIdentity(t *testing.T) {
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			if r.Method != http.MethodPost {
				t.Errorf("token method = %s", r.Method)
			}
			username, password, ok := r.BasicAuth()
			if !ok || username != "client-id" || password != "client-secret" {
				t.Error("token request did not use client basic auth")
			}
			if err := r.ParseForm(); err != nil {
				t.Error(err)
			}
			if r.Form.Get("grant_type") != "authorization_code" || r.Form.Get("code") != "one-time-code" {
				t.Errorf("token form = %v", r.Form)
			}
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"access_token":"access-token","token_type":"bearer","expires_in":3600,"scope":"identity read submit","refresh_token":"refresh-token"}`)
		case "/api/v1/me":
			if r.Header.Get("Authorization") != "Bearer access-token" {
				t.Errorf("identity authorization = %q", r.Header.Get("Authorization"))
			}
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"name":"testuser","id":"t2_example","created_utc":12345}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	store := configuredStore(t)
	client := NewRedditClient(store)
	client.httpClient = server.Client()
	client.tokenURL = server.URL + "/token"
	client.apiBase = server.URL
	client.now = func() time.Time { return time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC) }
	account, err := client.Exchange(context.Background(), "one-time-code")
	if err != nil {
		t.Fatalf("Exchange: %v", err)
	}
	if account.Username != "testuser" || account.RefreshToken != "refresh-token" {
		t.Fatalf("account = %#v", account)
	}
	stored := store.Snapshot().Account
	if stored == nil || stored.AccessToken != "access-token" || !stored.ExpiresAt.Equal(client.now().Add(time.Hour)) {
		t.Fatalf("stored account = %#v", stored)
	}
}

func TestRedditClientRefreshesTokenAndSubmitsOfficialForm(t *testing.T) {
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/token":
			if err := r.ParseForm(); err != nil {
				t.Error(err)
			}
			if r.Form.Get("grant_type") != "refresh_token" || r.Form.Get("refresh_token") != "old-refresh" {
				t.Errorf("refresh form = %v", r.Form)
			}
			fmt.Fprint(w, `{"access_token":"new-access","token_type":"bearer","expires_in":3600,"scope":"identity read submit"}`)
		case "/api/submit":
			if r.Header.Get("Authorization") != "Bearer new-access" {
				t.Errorf("submit authorization = %q", r.Header.Get("Authorization"))
			}
			if got := r.Header.Get("User-Agent"); got != "windows:reddit-scheduler:v1.0.0 (by /u/testuser)" {
				t.Errorf("user agent = %q", got)
			}
			if err := r.ParseForm(); err != nil {
				t.Error(err)
			}
			want := map[string]string{"api_type": "json", "sr": "golang", "kind": "self", "title": "Hello", "text": "Body"}
			for key, value := range want {
				if r.Form.Get(key) != value {
					t.Errorf("form %s = %q, want %q", key, r.Form.Get(key), value)
				}
			}
			w.Header().Set("X-Ratelimit-Remaining", "99")
			w.Header().Set("X-Ratelimit-Reset", "60")
			fmt.Fprint(w, `{"json":{"errors":[],"data":{"url":"https://reddit.com/r/golang/comments/abc/hello/","id":"abc","name":"t3_abc"}}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	store := configuredStore(t)
	mockNow := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	if err := store.SaveAccount(Account{Username: "testuser", AccessToken: "expired", RefreshToken: "old-refresh", ExpiresAt: mockNow.Add(-time.Hour)}); err != nil {
		t.Fatal(err)
	}
	client := NewRedditClient(store)
	client.httpClient = server.Client()
	client.tokenURL = server.URL + "/token"
	client.apiBase = server.URL
	client.now = func() time.Time { return mockNow }
	got, err := client.Submit(context.Background(), Post{Subreddit: "golang", Title: "Hello", Text: "Body"})
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}
	if got != "https://reddit.com/r/golang/comments/abc/hello/" {
		t.Fatalf("post URL = %q", got)
	}
	if store.Snapshot().Account.AccessToken != "new-access" || store.Snapshot().Account.RefreshToken != "old-refresh" {
		t.Fatal("refreshed credentials were not persisted correctly")
	}
}

func TestRedditClientLoadsCommunityRules(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/r/golang/about":
			if r.URL.Query().Get("raw_json") != "1" {
				t.Error("raw_json=1 missing")
			}
			json.NewEncoder(w).Encode(map[string]any{"kind": "t5", "data": map[string]any{"display_name": "golang", "title": "The Go Programming Language", "public_description": "Ask questions", "over18": false}})
		case "/r/golang/about/rules":
			json.NewEncoder(w).Encode(map[string]any{"rules": []map[string]any{{"kind": "all", "short_name": "Be constructive", "description": "Keep posts useful", "violation_reason": "Not constructive"}}, "site_rules": []string{}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	store := configuredStore(t)
	if err := store.SaveAccount(Account{Username: "testuser", AccessToken: "access", RefreshToken: "refresh", ExpiresAt: time.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	client := NewRedditClient(store)
	client.httpClient = server.Client()
	client.apiBase = server.URL
	community, err := client.Community(context.Background(), "golang")
	if err != nil {
		t.Fatalf("Community: %v", err)
	}
	if community.Name != "golang" || community.Title != "The Go Programming Language" || len(community.Rules) != 1 || community.Rules[0].Name != "Be constructive" {
		t.Fatalf("community = %#v", community)
	}
}
