package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/byteford-house/terraform-provider-vikunja/internal/client"
)

const (
	apiPath        = "/api/v1"
	requestTimeout = 30 * time.Second
	maxErrorLen    = 200
)

// jwtPattern matches anything shaped like a JWT (three base64url segments,
// the first starting with the encoded `{"`), so a token can never reach a
// diagnostic even if a server echoes one.
var jwtPattern = regexp.MustCompile(`eyJ[A-Za-z0-9_-]*\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]*`)

// scrub removes the given secrets and anything shaped like a JWT from s.
func scrub(s string, secrets ...string) string {
	for _, secret := range secrets {
		if secret != "" {
			s = strings.ReplaceAll(s, secret, "[redacted]")
		}
	}
	return jwtPattern.ReplaceAllString(s, "[redacted]")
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
		return "", errors.New("endpoint must not contain credentials; use the username and password attributes")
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
	c, err := client.NewClientWithResponses(base, client.WithHTTPClient(httpClient))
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

// newAPIClient returns a client that sends token as a Bearer token.
func newAPIClient(httpClient *http.Client, base, token string) (*client.ClientWithResponses, error) {
	return client.NewClientWithResponses(base,
		client.WithHTTPClient(httpClient),
		client.WithRequestEditorFn(func(_ context.Context, req *http.Request) error {
			req.Header.Set("Authorization", "Bearer "+token)
			return nil
		}),
	)
}
