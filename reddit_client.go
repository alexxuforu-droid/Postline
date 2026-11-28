package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

type CommunityRule struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

type Community struct {
	Name        string          `json:"name"`
	Title       string          `json:"title"`
	Description string          `json:"description"`
	NSFW        bool            `json:"nsfw"`
	Rules       []CommunityRule `json:"rules"`
}

type RedditClient struct {
	store        *Store
	httpClient   *http.Client
	apiBase      string
	tokenURL     string
	authorizeURL string
	now          func() time.Time
	rate         RateTracker
	tokenMu      sync.Mutex
}

func NewRedditClient(store *Store) *RedditClient {
	return &RedditClient{
		store:        store,
		httpClient:   &http.Client{Timeout: 45 * time.Second},
		apiBase:      "https://oauth.reddit.com",
		tokenURL:     "https://www.reddit.com/api/v1/access_token",
		authorizeURL: "https://www.reddit.com/api/v1/authorize",
		now:          time.Now,
	}
}

func (client *RedditClient) config() (AppConfig, error) {
	config := client.store.Snapshot().Config
	if config == nil || config.ClientID == "" || config.ClientSecret == "" || config.ContactUsername == "" || config.RedirectURI == "" {
		return AppConfig{}, errors.New("finish the Reddit app setup first")
	}
	return *config, nil
}

func (client *RedditClient) userAgent(config AppConfig) string {
	return "windows:reddit-scheduler:v1.0.0 (by /u/" + config.ContactUsername + ")"
}

func (client *RedditClient) AuthorizationURL(state string) (string, error) {
	config, err := client.config()
	if err != nil {
		return "", err
	}
	query := url.Values{
		"client_id":     {config.ClientID},
		"response_type": {"code"},
		"state":         {state},
		"redirect_uri":  {config.RedirectURI},
		"duration":      {"permanent"},
		"scope":         {"identity read submit"},
	}
	return client.authorizeURL + "?" + query.Encode(), nil
}

type tokenResponse struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    int    `json:"expires_in"`
}

func (client *RedditClient) Exchange(ctx context.Context, code string) (Account, error) {
	config, err := client.config()
	if err != nil {
		return Account{}, err
	}
	token, err := client.requestToken(ctx, config, url.Values{
		"grant_type":   {"authorization_code"},
		"code":         {code},
		"redirect_uri": {config.RedirectURI},
	})
	if err != nil {
		return Account{}, err
	}
	if token.RefreshToken == "" {
		return Account{}, errors.New("Reddit did not return a refresh token; authorize again with permanent access")
	}
	var identity struct {
		Name string `json:"name"`
	}
	if err := client.doJSON(ctx, http.MethodGet, "/api/v1/me", token.AccessToken, nil, &identity); err != nil {
		return Account{}, fmt.Errorf("read Reddit identity: %w", err)
	}
	if identity.Name == "" {
		return Account{}, errors.New("Reddit returned an empty account name")
	}
	account := Account{
		Username:     identity.Name,
		AccessToken:  token.AccessToken,
		RefreshToken: token.RefreshToken,
		ExpiresAt:    client.now().Add(time.Duration(token.ExpiresIn) * time.Second),
	}
	if err := client.store.SaveAccount(account); err != nil {
		return Account{}, err
	}
	return account, nil
}

func (client *RedditClient) requestToken(ctx context.Context, config AppConfig, form url.Values) (tokenResponse, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, client.tokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return tokenResponse{}, err
	}
	req.SetBasicAuth(config.ClientID, config.ClientSecret)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", client.userAgent(config))
	response, err := client.httpClient.Do(req)
	if err != nil {
		return tokenResponse{}, fmt.Errorf("contact Reddit authentication: %w", err)
	}
	defer response.Body.Close()
	body, err := readLimited(response.Body)
	if err != nil {
		return tokenResponse{}, err
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return tokenResponse{}, fmt.Errorf("Reddit authentication returned %s: %s", response.Status, responseSummary(body))
	}
	var token tokenResponse
	if err := json.Unmarshal(body, &token); err != nil {
		return tokenResponse{}, errors.New("Reddit returned unreadable authentication data")
	}
	if token.AccessToken == "" {
		return tokenResponse{}, errors.New("Reddit returned no access token")
	}
	return token, nil
}

func (client *RedditClient) accessToken(ctx context.Context) (string, error) {
	client.tokenMu.Lock()
	defer client.tokenMu.Unlock()
	config, err := client.config()
	if err != nil {
		return "", err
	}
	account := client.store.Snapshot().Account
	if account == nil {
		return "", errors.New("connect your Reddit account first")
	}
	if account.AccessToken != "" && client.now().Add(time.Minute).Before(account.ExpiresAt) {
		return account.AccessToken, nil
	}
	if account.RefreshToken == "" {
		return "", errors.New("Reddit refresh token is missing; reconnect your account")
	}
	token, err := client.requestToken(ctx, config, url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {account.RefreshToken},
	})
	if err != nil {
		return "", err
	}
	account.AccessToken = token.AccessToken
	account.ExpiresAt = client.now().Add(time.Duration(token.ExpiresIn) * time.Second)
	if token.RefreshToken != "" {
		account.RefreshToken = token.RefreshToken
	}
	if err := client.store.SaveAccount(*account); err != nil {
		return "", err
	}
	return token.AccessToken, nil
}

func (client *RedditClient) Submit(ctx context.Context, post Post) (string, error) {
	accessToken, err := client.accessToken(ctx)
	if err != nil {
		return "", err
	}
	form := url.Values{
		"api_type": {"json"},
		"sr":       {post.Subreddit},
		"title":    {post.Title},
	}
	if post.URL != "" {
		form.Set("kind", "link")
		form.Set("url", post.URL)
	} else {
		form.Set("kind", "self")
		form.Set("text", post.Text)
	}
	var body json.RawMessage
	if err := client.doJSON(ctx, http.MethodPost, "/api/submit", accessToken, form, &body); err != nil {
		return "", err
	}
	return parseSubmitResponse(body)
}

func (client *RedditClient) Community(ctx context.Context, name string) (Community, error) {
	if !subredditPattern.MatchString(name) {
		return Community{}, errors.New("enter a subreddit name without r/ or spaces")
	}
	accessToken, err := client.accessToken(ctx)
	if err != nil {
		return Community{}, err
	}
	escaped := url.PathEscape(name)
	var about struct {
		Data struct {
			Name        string `json:"display_name"`
			Title       string `json:"title"`
			Description string `json:"public_description"`
			NSFW        bool   `json:"over18"`
		} `json:"data"`
	}
	if err := client.doJSON(ctx, http.MethodGet, "/r/"+escaped+"/about", accessToken, nil, &about); err != nil {
		return Community{}, err
	}
	var rules struct {
		Rules []struct {
			Name        string `json:"short_name"`
			Description string `json:"description"`
		} `json:"rules"`
	}
	if err := client.doJSON(ctx, http.MethodGet, "/r/"+escaped+"/about/rules", accessToken, nil, &rules); err != nil {
		return Community{}, err
	}
	community := Community{
		Name:        about.Data.Name,
		Title:       about.Data.Title,
		Description: about.Data.Description,
		NSFW:        about.Data.NSFW,
		Rules:       make([]CommunityRule, len(rules.Rules)),
	}
	for i, rule := range rules.Rules {
		community.Rules[i] = CommunityRule{Name: rule.Name, Description: rule.Description}
	}
	return community, nil
}

func (client *RedditClient) doJSON(ctx context.Context, method, path, accessToken string, form url.Values, result any) error {
	config, err := client.config()
	if err != nil {
		return err
	}
	if delay := client.rate.Delay(client.now()); delay > 0 {
		timer := time.NewTimer(delay)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
		}
	}
	endpoint := client.apiBase + path
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	} else if method == http.MethodGet {
		endpoint += "?raw_json=1"
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", client.userAgent(config))
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	response, err := client.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("contact Reddit: %w", err)
	}
	defer response.Body.Close()
	client.rate.Observe(response.Header, client.now())
	responseBody, err := readLimited(response.Body)
	if err != nil {
		return err
	}
	if response.StatusCode == http.StatusTooManyRequests {
		return &RateLimitError{Message: "Reddit API rate limit reached", RetryAfter: httpRateLimitDelay(response.Header)}
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return fmt.Errorf("Reddit returned %s: %s", response.Status, responseSummary(responseBody))
	}
	if err := json.Unmarshal(responseBody, result); err != nil {
		return errors.New("Reddit returned unreadable JSON")
	}
	return nil
}

func readLimited(reader io.Reader) ([]byte, error) {
	body, err := io.ReadAll(io.LimitReader(reader, 2*1024*1024+1))
	if err != nil {
		return nil, fmt.Errorf("read Reddit response: %w", err)
	}
	if len(body) > 2*1024*1024 {
		return nil, errors.New("Reddit response exceeded 2 MB")
	}
	return body, nil
}

func responseSummary(body []byte) string {
	summary := strings.Join(strings.Fields(string(body)), " ")
	if len(summary) > 300 {
		summary = summary[:300] + "…"
	}
	if summary == "" {
		return "no details returned"
	}
	return summary
}
