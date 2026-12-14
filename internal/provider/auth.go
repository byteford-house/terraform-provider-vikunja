package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/byteford-house/terraform-provider-vikunja/internal/client"
)

const (
	apiPath        = "/api/v1"
	requestTimeout = 30 * time.Second
	maxErrorLen    = 200

	// lockedRetryAttempts is how often a write is sent in total when the
	// server keeps answering 500; lockedRetryDelay is the wait before the
	// first repeat and doubles each time (100+200+400+800ms in all).
	lockedRetryAttempts = 5
	lockedRetryDelay    = 100 * time.Millisecond
)

// jwtPattern matches anything shaped like a JWT (three base64url segments,
// the first starting with the encoded `{"`), and apiTokenPattern anything
// shaped like a Vikunja API token ("tk_" and 40 hex digits), so a token can
// never reach a diagnostic even if a server echoes one.
var (
	jwtPattern      = regexp.MustCompile(`eyJ[A-Za-z0-9_-]*\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]*`)
	apiTokenPattern = regexp.MustCompile(`tk_[0-9a-fA-F]{40}`)
)

// scrub removes the given secrets and anything shaped like a JWT or an API
// token from s.
func scrub(s string, secrets ...string) string {
	for _, secret := range secrets {
		if secret != "" {
			s = strings.ReplaceAll(s, secret, "[redacted]")
		}
	}
	return apiTokenPattern.ReplaceAllString(jwtPattern.ReplaceAllString(s, "[redacted]"), "[redacted]")
}

// apiURL turns the configured endpoint (the instance's base URL, optionally
// already ending in /api/v1) into the API base URL used by the client.
func apiURL(endpoint string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(endpoint))
	if err != nil {
		return "", errors.New("endpoint is not a valid URL")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", errors.New("endpoint must start with http:// or https://")
	}
	if u.Host == "" {
		return "", errors.New("endpoint has no host")
	}
	if u.User != nil {
		return "", errors.New("endpoint must not contain credentials; use the api_token attribute, or username and password")
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return "", errors.New("endpoint must not contain a query or fragment")
	}
	base := strings.TrimSuffix(strings.TrimRight(u.Path, "/"), apiPath)
	return u.Scheme + "://" + u.Host + strings.TrimRight(base, "/") + apiPath, nil
}

// serverMessage returns the "message" field of a Vikunja error body, cut to a
// sane length. It never returns the raw body.
func serverMessage(body []byte) string {
	var m struct {
		Message string `json:"message"`
	}
	if json.Unmarshal(body, &m) != nil {
		return ""
	}
	if len(m.Message) > maxErrorLen {
		return m.Message[:maxErrorLen] + "..."
	}
	return m.Message
}

// describeStatus formats an unexpected HTTP answer for a diagnostic.
func describeStatus(status int, body []byte) string {
	msg := fmt.Sprintf("HTTP %d", status)
	if m := serverMessage(body); m != "" {
		msg += ": " + m
	}
	return scrub(msg)
}

// login exchanges the username and password for a JWT using POST /login.
// Errors never contain the password or a token.
func login(ctx context.Context, httpClient *http.Client, base, username, password string) (string, error) {
	c, err := client.NewClientWithResponses(base, client.WithHTTPClient(withRetries(httpClient)))
	if err != nil {
		return "", err
	}
	resp, err := c.LoginWithResponse(ctx, client.LoginJSONRequestBody{Username: &username, Password: &password})
	if err != nil {
		return "", errors.New(scrub(err.Error(), password))
	}
	if resp.StatusCode() != http.StatusOK || resp.JSON200 == nil || resp.JSON200.Token == nil || *resp.JSON200.Token == "" {
		return "", errors.New(scrub(describeStatus(resp.StatusCode(), resp.Body), password))
	}
	return *resp.JSON200.Token, nil
}

// serialWrites sends one write (anything but GET and HEAD) at a time. Vikunja
// on SQLite answers 500 "database is locked" to concurrent writes, and
// Terraform runs up to 10 operations in parallel. Reads are not held back.
type serialWrites struct {
	next http.RoundTripper
	mu   sync.Mutex
}

func (s *serialWrites) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Method != http.MethodGet && req.Method != http.MethodHead {
		s.mu.Lock()
		defer s.mu.Unlock()
	}
	return s.next.RoundTrip(req)
}

// retryFailedWrites repeats a write that the server answered with 500.
//
// Vikunja on SQLite runs its event listeners (notifications, audit rows)
// after the request that fired them has been answered. A listener commit
// that lands between the first read and the first write of the next request
// makes SQLite refuse that write at once (SQLITE_BUSY_SNAPSHOT, so the
// busy timeout does not help) and the server answers 500 "database is
// locked". serialWrites cannot prevent this: it only orders this client's
// own requests, and the listener is the server's. The failed request ran in
// a transaction that was rolled back, so repeating it applies it once.
//
// The answer body is only {"message":"Internal Server Error"}, so a 500
// cannot be told from other causes; the number of attempts is small and the
// last answer is returned unchanged.
type retryFailedWrites struct {
	next http.RoundTripper
}

func (r *retryFailedWrites) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Method == http.MethodGet || req.Method == http.MethodHead {
		return r.next.RoundTrip(req)
	}
	delay := lockedRetryDelay
	for attempt := 1; ; attempt++ {
		resp, err := r.next.RoundTrip(req)
		if err != nil || resp.StatusCode != http.StatusInternalServerError || attempt >= lockedRetryAttempts {
			return resp, err
		}
		again := req.Clone(req.Context())
		if req.Body != nil && req.Body != http.NoBody {
			if req.GetBody == nil {
				return resp, nil
			}
			if again.Body, err = req.GetBody(); err != nil {
				return resp, nil
			}
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		select {
		case <-time.After(delay):
		case <-req.Context().Done():
			if again.Body != nil {
				_ = again.Body.Close()
			}
			return nil, req.Context().Err()
		}
		delay *= 2
		req = again
	}
}

// withRetries returns a copy of httpClient whose transport repeats failed writes.
func withRetries(httpClient *http.Client) *http.Client {
	hc := *httpClient
	next := hc.Transport
	if next == nil {
		next = http.DefaultTransport
	}
	hc.Transport = &retryFailedWrites{next: next}
	return &hc
}

// newAPIClient returns a client that sends token as a Bearer token.
func newAPIClient(httpClient *http.Client, base, token string) (*client.ClientWithResponses, error) {
	hc := *withRetries(httpClient)
	hc.Transport = &serialWrites{next: hc.Transport}
	return client.NewClientWithResponses(base,
		client.WithHTTPClient(&hc),
		client.WithRequestEditorFn(func(_ context.Context, req *http.Request) error {
			req.Header.Set("Authorization", "Bearer "+token)
			return nil
		}),
	)
}
