package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type fakeReddit struct {
	community Community
	exchange  Account
}

func (fake *fakeReddit) AuthorizationURL(state string) (string, error) {
	return "https://reddit.test/authorize?state=" + state, nil
}
func (fake *fakeReddit) Exchange(context.Context, string) (Account, error) {
	return fake.exchange, nil
}
func (fake *fakeReddit) Submit(context.Context, Post) (string, error) {
	return "", errors.New("not used")
}
func (fake *fakeReddit) Community(context.Context, string) (Community, error) {
	return fake.community, nil
}

type writerFunc func(context.Context, GenerateRequest) ([]DraftInput, error)

func (fn writerFunc) Generate(ctx context.Context, request GenerateRequest) ([]DraftInput, error) {
	return fn(ctx, request)
}

func newTestServer(t *testing.T) (*Server, *Store, *fakeReddit) {
	t.Helper()
	store, err := OpenStore(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	reddit := &fakeReddit{community: Community{Name: "golang", Title: "Go", Rules: []CommunityRule{{Name: "Be useful"}}}}
	server := NewServer(store, reddit, writerFunc(func(context.Context, GenerateRequest) ([]DraftInput, error) {
		return []DraftInput{{Title: "Generated one", Text: "Body one"}, {Title: "Generated two", Text: "Body two"}}, nil
	}), "http://127.0.0.1:4142/api/auth/reddit/callback")
	return server, store, reddit
}

func apiRequest(t *testing.T, handler http.Handler, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var encoded bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&encoded).Encode(body); err != nil {
			t.Fatal(err)
		}
	}
	request := httptest.NewRequest(method, path, &encoded)
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	return response
}

func TestStatusNeverExposesSecrets(t *testing.T) {
	server, store, _ := newTestServer(t)
	if err := store.SaveConfig(AppConfig{ClientID: "public-client", ClientSecret: "never-return-this", ContactUsername: "testuser", RedirectURI: "http://localhost/callback"}); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveAccount(Account{Username: "testuser", AccessToken: "access-secret", RefreshToken: "refresh-secret"}); err != nil {
		t.Fatal(err)
	}
	response := apiRequest(t, server.Handler(), http.MethodGet, "/api/status", nil)
	if response.Code != http.StatusOK {
		t.Fatalf("status code = %d: %s", response.Code, response.Body.String())
	}
	body := response.Body.String()
	for _, secret := range []string{"never-return-this", "access-secret", "refresh-secret"} {
		if strings.Contains(body, secret) {
			t.Fatalf("status leaked %q", secret)
		}
	}
	var status struct {
		Configured bool   `json:"configured"`
		Account    string `json:"account"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &status); err != nil {
		t.Fatal(err)
	}
	if !status.Configured || status.Account != "testuser" {
		t.Fatalf("status = %s", body)
	}
}

func TestSetupAndOAuthState(t *testing.T) {
	server, store, _ := newTestServer(t)
	response := apiRequest(t, server.Handler(), http.MethodPost, "/api/setup", map[string]string{
		"clientId": "client-id", "clientSecret": "client-secret", "contactUsername": "testuser",
	})
	if response.Code != http.StatusOK {
		t.Fatalf("setup code = %d: %s", response.Code, response.Body.String())
	}
	config := store.Snapshot().Config
	if config == nil || config.RedirectURI != "http://127.0.0.1:4142/api/auth/reddit/callback" {
		t.Fatalf("saved config = %#v", config)
	}

	request := httptest.NewRequest(http.MethodGet, "/api/auth/reddit", nil)
	authResponse := httptest.NewRecorder()
	server.Handler().ServeHTTP(authResponse, request)
	if authResponse.Code != http.StatusTemporaryRedirect || !strings.Contains(authResponse.Header().Get("Location"), "state=") {
		t.Fatalf("auth response = %d %s", authResponse.Code, authResponse.Header().Get("Location"))
	}

	callback := apiRequest(t, server.Handler(), http.MethodGet, "/api/auth/reddit/callback?state=wrong&code=code", nil)
	if callback.Code != http.StatusBadRequest {
		t.Fatalf("callback with wrong state = %d", callback.Code)
	}
}

func TestManualAndAutonomousSeriesCreation(t *testing.T) {
	server, store, _ := newTestServer(t)
	start := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	manual := map[string]any{
		"mode": "manual", "subreddit": "golang", "startAt": start, "intervalMinutes": 0, "rulesConfirmed": true,
		"posts": []map[string]string{{"title": "Manual one", "text": "Body one"}},
	}
	response := apiRequest(t, server.Handler(), http.MethodPost, "/api/series", manual)
	if response.Code != http.StatusCreated {
		t.Fatalf("manual create = %d: %s", response.Code, response.Body.String())
	}

	autonomous := map[string]any{
		"mode": "autonomous", "subreddit": "golang", "brief": "Write useful Go discussions", "count": 2,
		"startAt": start, "intervalMinutes": 15, "rulesConfirmed": true,
	}
	response = apiRequest(t, server.Handler(), http.MethodPost, "/api/series", autonomous)
	if response.Code != http.StatusCreated {
		t.Fatalf("autonomous create = %d: %s", response.Code, response.Body.String())
	}
	state := store.Snapshot()
	if len(state.Series) != 2 || len(state.Series[1].Posts) != 2 {
		t.Fatalf("stored series = %#v", state.Series)
	}
	if state.Series[1].Posts[1].Title != "Generated two" || !state.Series[1].Posts[1].ScheduledAt.After(state.Series[1].Posts[0].ScheduledAt) {
		t.Fatalf("autonomous posts = %#v", state.Series[1].Posts)
	}
}

func TestGenerateOnlyDoesNotSchedule(t *testing.T) {
	server, store, _ := newTestServer(t)
	response := apiRequest(t, server.Handler(), http.MethodPost, "/api/drafts/generate", map[string]any{
		"subreddit": "golang", "brief": "Useful Go discussions", "count": 2,
	})
	if response.Code != http.StatusOK {
		t.Fatalf("generate = %d: %s", response.Code, response.Body.String())
	}
	if len(store.Snapshot().Series) != 0 {
		t.Fatal("draft generation scheduled posts")
	}
	var payload struct {
		Posts []DraftInput `json:"posts"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil || len(payload.Posts) != 2 {
		t.Fatalf("generated payload = %s, err=%v", response.Body.String(), err)
	}
}

func TestCancelAndRetryConfirmation(t *testing.T) {
	server, store, _ := newTestServer(t)
	now := time.Now()
	series := makeTestSeries(t, now)
	if err := store.AddSeries(series); err != nil {
		t.Fatal(err)
	}
	claimed, ok, err := store.ClaimNextDue(series.Posts[0].ScheduledAt)
	if err != nil || !ok {
		t.Fatal("could not arrange failed post")
	}
	if err := store.FailPost(claimed.ID, "check before retry"); err != nil {
		t.Fatal(err)
	}

	response := apiRequest(t, server.Handler(), http.MethodPost, "/api/posts/"+claimed.ID+"/retry", map[string]bool{"confirmed": false})
	if response.Code != http.StatusBadRequest {
		t.Fatalf("unconfirmed retry = %d", response.Code)
	}
	response = apiRequest(t, server.Handler(), http.MethodPost, "/api/posts/"+claimed.ID+"/retry", map[string]bool{"confirmed": true})
	if response.Code != http.StatusOK {
		t.Fatalf("confirmed retry = %d: %s", response.Code, response.Body.String())
	}
	response = apiRequest(t, server.Handler(), http.MethodPost, "/api/series/"+series.ID+"/cancel", map[string]any{})
	if response.Code != http.StatusOK {
		t.Fatalf("cancel = %d: %s", response.Code, response.Body.String())
	}
}

func TestMutationsRejectCrossOriginRequests(t *testing.T) {
	server, _, _ := newTestServer(t)
	body := strings.NewReader(`{"clientId":"id","clientSecret":"secret","contactUsername":"testuser"}`)
	request := httptest.NewRequest(http.MethodPost, "/api/setup", body)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Origin", "https://attacker.example")
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusForbidden {
		t.Fatalf("cross-origin setup = %d", response.Code)
	}
}
