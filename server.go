package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"time"
)

type RedditAPI interface {
	Poster
	AuthorizationURL(string) (string, error)
	Exchange(context.Context, string) (Account, error)
	Community(context.Context, string) (Community, error)
}

type DraftWriter interface {
	Generate(context.Context, GenerateRequest) ([]DraftInput, error)
}

type Server struct {
	store          *Store
	reddit         RedditAPI
	writer         DraftWriter
	redirectURI    string
	now            func() time.Time
	agentAvailable bool
	states         map[string]time.Time
	stateMu        sync.Mutex
}

var redditUsernamePattern = regexp.MustCompile(`^[A-Za-z0-9_-]{3,20}$`)

func NewServer(store *Store, reddit RedditAPI, writer DraftWriter, redirectURI string) *Server {
	_, agentErr := exec.LookPath("opencode")
	return &Server{
		store:          store,
		reddit:         reddit,
		writer:         writer,
		redirectURI:    redirectURI,
		now:            time.Now,
		agentAvailable: agentErr == nil,
		states:         make(map[string]time.Time),
	}
}

func (server *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/health", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	})
	mux.HandleFunc("GET /api/status", server.handleStatus)
	mux.HandleFunc("POST /api/setup", server.handleSetup)
	mux.HandleFunc("GET /api/auth/reddit", server.handleAuth)
	mux.HandleFunc("GET /api/auth/reddit/callback", server.handleCallback)
	mux.HandleFunc("GET /api/subreddits/{name}", server.handleCommunity)
	mux.HandleFunc("POST /api/drafts/generate", server.handleGenerate)
	mux.HandleFunc("POST /api/series", server.handleCreateSeries)
	mux.HandleFunc("POST /api/series/{id}/cancel", server.handleCancel)
	mux.HandleFunc("POST /api/posts/{id}/retry", server.handleRetry)
	mux.Handle("GET /", http.FileServer(http.Dir("web/dist")))
	return originGuard(securityHeaders(mux))
}

func (server *Server) handleStatus(w http.ResponseWriter, _ *http.Request) {
	state := server.store.Snapshot()
	response := struct {
		Configured     bool     `json:"configured"`
		Account        string   `json:"account,omitempty"`
		Series         []Series `json:"series"`
		AgentAvailable bool     `json:"agentAvailable"`
		RedirectURI    string   `json:"redirectUri"`
	}{
		Configured:     state.Config != nil && state.Config.ClientID != "" && state.Config.ClientSecret != "",
		Series:         state.Series,
		AgentAvailable: server.agentAvailable,
		RedirectURI:    server.redirectURI,
	}
	if state.Account != nil {
		response.Account = state.Account.Username
	}
	writeJSON(w, http.StatusOK, response)
}

func (server *Server) handleSetup(w http.ResponseWriter, r *http.Request) {
	var input struct {
		ClientID        string `json:"clientId"`
		ClientSecret    string `json:"clientSecret"`
		ContactUsername string `json:"contactUsername"`
	}
	if err := decodeJSON(w, r, &input); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if strings.TrimSpace(input.ClientID) == "" || len(input.ClientID) > 200 {
		writeError(w, http.StatusBadRequest, errors.New("enter a valid Reddit client ID"))
		return
	}
	if strings.TrimSpace(input.ClientSecret) == "" || len(input.ClientSecret) > 500 {
		writeError(w, http.StatusBadRequest, errors.New("enter a valid Reddit client secret"))
		return
	}
	if !redditUsernamePattern.MatchString(input.ContactUsername) {
		writeError(w, http.StatusBadRequest, errors.New("enter your Reddit username for the required API user agent"))
		return
	}
	config := AppConfig{ClientID: input.ClientID, ClientSecret: input.ClientSecret, ContactUsername: input.ContactUsername, RedirectURI: server.redirectURI}
	if err := server.store.SaveConfig(config); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"configured": true})
}

func (server *Server) handleAuth(w http.ResponseWriter, r *http.Request) {
	state := newID()
	authorizationURL, err := server.reddit.AuthorizationURL(state)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	server.stateMu.Lock()
	for key, expires := range server.states {
		if server.now().After(expires) {
			delete(server.states, key)
		}
	}
	server.states[state] = server.now().Add(10 * time.Minute)
	server.stateMu.Unlock()
	http.Redirect(w, r, authorizationURL, http.StatusTemporaryRedirect)
}

func (server *Server) handleCallback(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Get("error") != "" {
		writeError(w, http.StatusBadRequest, errors.New("Reddit authorization was not completed"))
		return
	}
	state := r.URL.Query().Get("state")
	server.stateMu.Lock()
	expires, ok := server.states[state]
	if ok {
		delete(server.states, state)
	}
	server.stateMu.Unlock()
	if !ok || server.now().After(expires) || r.URL.Query().Get("code") == "" {
		writeError(w, http.StatusBadRequest, errors.New("authorization state is invalid or expired; connect again"))
		return
	}
	if _, err := server.reddit.Exchange(r.Context(), r.URL.Query().Get("code")); err != nil {
		writeError(w, http.StatusBadGateway, err)
		return
	}
	http.Redirect(w, r, "/?connected=1", http.StatusSeeOther)
}

func (server *Server) handleCommunity(w http.ResponseWriter, r *http.Request) {
	community, err := server.reddit.Community(r.Context(), r.PathValue("name"))
	if err != nil {
		writeError(w, http.StatusBadGateway, err)
		return
	}
	writeJSON(w, http.StatusOK, community)
}

func (server *Server) handleGenerate(w http.ResponseWriter, r *http.Request) {
	var input GenerateRequest
	if err := decodeJSON(w, r, &input); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	community, err := server.reddit.Community(r.Context(), input.Subreddit)
	if err != nil {
		writeError(w, http.StatusBadGateway, err)
		return
	}
	input.Rules = community.Rules
	drafts, err := server.writer.Generate(r.Context(), input)
	if err != nil {
		writeError(w, http.StatusBadGateway, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string][]DraftInput{"posts": drafts})
}

func (server *Server) handleCreateSeries(w http.ResponseWriter, r *http.Request) {
	var input struct {
		SeriesInput
		Mode  string `json:"mode"`
		Brief string `json:"brief"`
		Count int    `json:"count"`
	}
	if err := decodeJSON(w, r, &input); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if !input.RulesConfirmed {
		writeError(w, http.StatusBadRequest, errors.New("review and confirm the subreddit rules first"))
		return
	}
	if input.Mode == "" {
		input.Mode = "manual"
	}
	var series Series
	var err error
	if input.Mode == "manual" {
		series, err = NewSeries(input.SeriesInput, server.now())
		if err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
	} else if input.Mode != "autonomous" {
		writeError(w, http.StatusBadRequest, errors.New("writing mode must be manual or autonomous"))
		return
	}
	community, err := server.reddit.Community(r.Context(), input.Subreddit)
	if err != nil {
		writeError(w, http.StatusBadGateway, err)
		return
	}
	if input.Mode == "autonomous" {
		drafts, generateErr := server.writer.Generate(r.Context(), GenerateRequest{
			Subreddit: input.Subreddit,
			Brief:     input.Brief,
			Count:     input.Count,
			Rules:     community.Rules,
		})
		if generateErr != nil {
			writeError(w, http.StatusBadGateway, generateErr)
			return
		}
		input.Posts = drafts
		series, err = NewSeries(input.SeriesInput, server.now())
		if err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
	}
	if err := server.store.AddSeries(series); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusCreated, series)
}

func (server *Server) handleCancel(w http.ResponseWriter, r *http.Request) {
	if err := server.store.CancelSeries(r.PathValue("id")); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"cancelled": true})
}

func (server *Server) handleRetry(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Confirmed bool `json:"confirmed"`
	}
	if err := decodeJSON(w, r, &input); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if !input.Confirmed {
		writeError(w, http.StatusBadRequest, errors.New("check your Reddit account, then confirm the retry"))
		return
	}
	if err := server.store.RetryPost(r.PathValue("id"), server.now()); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"scheduled": true})
}

func decodeJSON(w http.ResponseWriter, r *http.Request, target any) error {
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		return errors.New("request must use application/json")
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2*1024*1024))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return fmt.Errorf("invalid JSON request: %w", err)
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		return errors.New("request must contain one JSON object")
	}
	return nil
}

func originGuard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		if r.Method != http.MethodGet && origin != "" && origin != "http://"+r.Host && origin != "https://"+r.Host {
			writeError(w, http.StatusForbidden, errors.New("cross-origin requests are not allowed"))
			return
		}
		next.ServeHTTP(w, r)
	})
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Frame-Options", "DENY")
		if strings.HasPrefix(r.URL.Path, "/api/") {
			w.Header().Set("Cache-Control", "no-store")
		}
		next.ServeHTTP(w, r)
	})
}

func writeError(w http.ResponseWriter, status int, err error) {
	writeJSON(w, status, map[string]string{"error": err.Error()})
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
