package check

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/datakaveri/dx-common-go/internal/resilience"
	"github.com/datakaveri/dx-common-go/platform/security/workload/issuer"
)

// AuthzWorkload is dx-authz-go's workload name: the audience of the workload
// credential the client attaches to each call.
const AuthzWorkload = "dx-authz-go"

// checkPath is the endpoint this package is about.
const checkPath = "/v1/check"

// defaultTimeout bounds one call when Config.Timeout is zero. A check sits on
// the request path of the caller, so it is short.
const defaultTimeout = 2 * time.Second

// Config configures a Client. Services embed it in their own configuration, so
// its mapstructure keys are part of their config files.
type Config struct {
	// BaseURL is dx-authz-go's root URL, e.g. "http://dx-authz-go:8080".
	// Required.
	BaseURL string `mapstructure:"base_url"`
	// Timeout bounds one call. Zero means 2 seconds.
	Timeout time.Duration `mapstructure:"timeout"`
	// ServiceToken, when set, is sent as "Authorization: Bearer <token>" on
	// every call, for a dx-authz-go that requires one.
	ServiceToken string `mapstructure:"service_token"`
	// ServiceName is not used. It named the caller in an identity scheme that
	// has been removed (the shared-secret pseudo-user, ROADMAP P0-17); it is
	// kept so that config files which still set service_name keep loading.
	// The caller's identity is now Workload.
	ServiceName string `mapstructure:"service_name"`
	// Workload, when set, attaches a workload credential (a Keycloak token
	// addressed to AuthzWorkload) to every call, so dx-authz-go knows which
	// service is asking. Nil sends no identity. It is a live client built in
	// main, not a config value, so it is not decoded from the config file.
	Workload *issuer.Source `mapstructure:"-"`
}

// Client calls dx-authz-go's POST /v1/check. It is safe for concurrent use;
// build one per service and reuse it.
//
// Deprecated: ask for decisions with platform/authz/client (AuthZEN). This
// client stays while dx-gateway-go enforces through /v1/check (AUTHZEN_MODE
// legacy or shadow) and services keep authz.mode=legacy; it is removed when
// the last of them has moved.
type Client struct {
	cfg  Config
	http *http.Client
}

// New builds a Client. Config.BaseURL is required.
//
// Deprecated: see Client.
func New(cfg Config) (*Client, error) {
	if cfg.BaseURL == "" {
		return nil, fmt.Errorf("authz check: BaseURL is required")
	}
	cfg.BaseURL = strings.TrimRight(cfg.BaseURL, "/")
	if cfg.Timeout == 0 {
		cfg.Timeout = defaultTimeout
	}
	// dx-authz-go is on every caller's request path. When it is down, the
	// circuit breaker fails calls at once instead of making each one wait
	// for the full timeout. The check is a POST, and this HTTP client retries
	// only idempotent methods, so a check is never sent twice.
	httpClient := resilience.NewHTTPClient(
		resilience.WithClientTimeout(cfg.Timeout),
		resilience.WithBreaker(resilience.NewCircuitBreaker(
			resilience.WithFailureThreshold(5),
			resilience.WithCooldown(10*time.Second),
		)),
	)
	return &Client{cfg: cfg, http: httpClient}, nil
}

// Check asks dx-authz-go whether the subject has the relation on the resource.
//
// A deny is a Response with Allowed false and a nil error. An error means no
// decision was obtained: the credential could not be minted, dx-authz-go could
// not be reached, it answered 4xx or 5xx, or its answer could not be read. A
// caller enforcing access must treat an error as a deny.
func (c *Client) Check(ctx context.Context, req Request) (*Response, error) {
	body, err := json.Marshal(req)
	if err != nil {
		return nil, fmt.Errorf("authz check: encode request: %w", err)
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.cfg.BaseURL+checkPath, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("authz check: build request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json")
	if c.cfg.ServiceToken != "" {
		httpReq.Header.Set("Authorization", "Bearer "+c.cfg.ServiceToken)
	}
	if c.cfg.Workload != nil {
		// A credential that cannot be minted fails the call. There is no
		// other identity to fall back to, and an unidentified call would be
		// refused by dx-authz-go anyway.
		if err := c.cfg.Workload.Authorize(ctx, httpReq, AuthzWorkload); err != nil {
			return nil, fmt.Errorf("authz check: workload credential: %w", err)
		}
	}

	resp, err := c.http.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("authz check: POST %s: %w", checkPath, err)
	}
	defer resp.Body.Close()
	// A failed read leaves a partial body; the status check or the decode
	// below then reports the problem, so the read error itself adds nothing.
	respBody, _ := io.ReadAll(resp.Body)

	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("authz check: POST %s: status %d: %s",
			checkPath, resp.StatusCode, strings.TrimSpace(string(respBody)))
	}
	var out Response
	if err := decodeDecision(respBody, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// decodeDecision reads a /v1/check answer into out. An empty body leaves out
// as it is (a deny).
//
// dx-authz-go answers with the platform envelope, where the decision is under
// "result" (singular). Reading only "results" once made every decision look
// like a deny, and the gateway refused every request it checked (finding F34).
// "results", used by older bodies, and a bare decision are still accepted.
func decodeDecision(body []byte, out *Response) error {
	if len(body) == 0 {
		return nil
	}
	var envelope struct {
		Result  json.RawMessage `json:"result"`
		Results json.RawMessage `json:"results"`
	}
	if err := json.Unmarshal(body, &envelope); err == nil {
		payload := envelope.Result
		if len(payload) == 0 {
			payload = envelope.Results
		}
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, out); err != nil {
				return fmt.Errorf("authz check: decode result: %w", err)
			}
			return nil
		}
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("authz check: decode response: %w", err)
	}
	return nil
}
