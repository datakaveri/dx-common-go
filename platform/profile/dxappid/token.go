package dxappid

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// tokenSource fetches and caches a Keycloak service-account token via the
// client-credentials grant. The token authenticates this service to the
// controlplane's gRPC ServiceAuthInterceptor.
type tokenSource struct {
	cfg  Config
	http *http.Client

	mu           sync.Mutex
	token        string
	expiresAt    time.Time
	failures     int
	cooldownEnd  time.Time
}

const (
	tokenBreakerThreshold = 5
	tokenBreakerCooldown  = 15 * time.Second
)

func newTokenSource(cfg Config) *tokenSource {
	return &tokenSource{
		cfg:  cfg,
		http: &http.Client{Timeout: 10 * time.Second},
	}
}

// Token returns a valid bearer token, refreshing when within 30s of expiry.
func (t *tokenSource) Token(ctx context.Context) (string, error) {
	t.mu.Lock()
	defer t.mu.Unlock()

	if t.token != "" && time.Now().Add(30*time.Second).Before(t.expiresAt) {
		return t.token, nil
	}
	if !t.cooldownEnd.IsZero() && time.Now().Before(t.cooldownEnd) {
		return "", fmt.Errorf("appid token: circuit breaker open until %s", t.cooldownEnd.UTC().Format(time.RFC3339))
	}

	form := url.Values{
		"grant_type":    {"client_credentials"},
		"client_id":     {t.cfg.ClientID},
		"client_secret": {t.cfg.ClientSecret},
		"scope":         {t.cfg.scope()},
	}
	encoded := form.Encode()

	var resp *http.Response
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return "", ctx.Err()
			case <-time.After(time.Duration(attempt) * 50 * time.Millisecond):
			}
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.cfg.TokenURL, strings.NewReader(encoded))
		if err != nil {
			return "", fmt.Errorf("appid token: build request: %w", err)
		}
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

		resp, lastErr = t.http.Do(req)
		if lastErr == nil && resp.StatusCode < http.StatusInternalServerError && resp.StatusCode != http.StatusTooManyRequests {
			break
		}
		if resp != nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			resp = nil
		}
	}
	if lastErr != nil {
		t.recordFailure()
		return "", fmt.Errorf("appid token: request: %w", lastErr)
	}
	if resp == nil {
		t.recordFailure()
		return "", fmt.Errorf("appid token: keycloak unavailable after retries")
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		if resp.StatusCode >= http.StatusInternalServerError {
			t.recordFailure()
		}
		return "", fmt.Errorf("appid token: keycloak returned %d", resp.StatusCode)
	}
	t.failures = 0
	t.cooldownEnd = time.Time{}

	var body struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return "", fmt.Errorf("appid token: decode response: %w", err)
	}
	if body.AccessToken == "" {
		return "", fmt.Errorf("appid token: empty access_token")
	}

	t.token = body.AccessToken
	t.expiresAt = time.Now().Add(time.Duration(body.ExpiresIn) * time.Second)
	return t.token, nil
}

func (t *tokenSource) recordFailure() {
	t.failures++
	if t.failures >= tokenBreakerThreshold {
		t.cooldownEnd = time.Now().Add(tokenBreakerCooldown)
		t.failures = 0
	}
}
