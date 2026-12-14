package provider

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestAPIURL(t *testing.T) {
	tests := []struct {
		in, want, wantErr string
	}{
		{in: "http://localhost:3456", want: "http://localhost:3456/api/v1"},
		{in: "https://vikunja.example.com/", want: "https://vikunja.example.com/api/v1"},
		{in: "https://vikunja.example.com/api/v1", want: "https://vikunja.example.com/api/v1"},
		{in: "https://vikunja.example.com/api/v1/", want: "https://vikunja.example.com/api/v1"},
		{in: "https://example.com/vikunja", want: "https://example.com/vikunja/api/v1"},
		{in: "localhost:3456", wantErr: "http:// or https://"},
		{in: "ftp://example.com", wantErr: "http:// or https://"},
		{in: "http://", wantErr: "no host"},
		{in: "http://u:p@example.com", wantErr: "credentials"},
		{in: "http://example.com?x=1", wantErr: "query"},
	}
	for _, tt := range tests {
		got, err := apiURL(tt.in)
		if tt.wantErr != "" {
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("apiURL(%q) error = %v, want it to contain %q", tt.in, err, tt.wantErr)
			}
			if err != nil && strings.Contains(err.Error(), "p@") {
				t.Errorf("apiURL(%q) error leaks the URL: %v", tt.in, err)
			}
			continue
		}
		if err != nil || got != tt.want {
			t.Errorf("apiURL(%q) = %q, %v; want %q", tt.in, got, err, tt.want)
		}
	}
}

func TestScrub(t *testing.T) {
	got := scrub("pw hunter2 and "+testJWT+" end", "hunter2", "")
	if strings.Contains(got, "hunter2") || strings.Contains(got, "eyJ") {
		t.Errorf("scrub left a secret: %q", got)
	}
	if !strings.HasPrefix(got, "pw ") || !strings.HasSuffix(got, " end") {
		t.Errorf("scrub removed too much: %q", got)
	}
}

func TestScrubRemovesAPITokens(t *testing.T) {
	// Anything shaped like a Vikunja API token goes, even one the provider was
	// never given (a server that echoes another token), and so does an
	// explicit secret of any shape.
	other := "tk_" + strings.Repeat("ab", 20)
	got := scrub("sent "+testAPIToken+" but "+other+" and odd-secret end", testAPIToken, "odd-secret")
	for _, secret := range []string{testAPIToken, other, "odd-secret", "tk_"} {
		if strings.Contains(got, secret) {
			t.Errorf("scrub left %q: %q", secret, got)
		}
	}
	if !strings.HasPrefix(got, "sent ") || !strings.HasSuffix(got, " end") {
		t.Errorf("scrub removed too much: %q", got)
	}
	if got := scrub("task_list and tk_short"); got != "task_list and tk_short" {
		t.Errorf("scrub changed text that holds no token: %q", got)
	}
}

func TestLogin(t *testing.T) {
	srv := fakeVikunja(t, nil)
	base, err := apiURL(srv.URL)
	if err != nil {
		t.Fatal(err)
	}

	token, err := login(context.Background(), http.DefaultClient, base, "admin", testPassword)
	if err != nil || token != testJWT {
		t.Fatalf("login = %q, %v; want the token", token, err)
	}

	_, err = login(context.Background(), http.DefaultClient, base, "admin", "wrong")
	if err == nil || !strings.Contains(err.Error(), "HTTP 412") {
		t.Fatalf("login with a bad password: err = %v, want HTTP 412", err)
	}
	if strings.Contains(err.Error(), testJWT) {
		t.Errorf("error contains a JWT: %v", err)
	}
}

func TestLoginDoesNotLeakPasswordOnTransportError(t *testing.T) {
	_, err := login(context.Background(), http.DefaultClient, "http://127.0.0.1:1/api/v1", "admin", "s3cret-pw")
	if err == nil {
		t.Fatal("expected a connection error")
	}
	if strings.Contains(err.Error(), "s3cret-pw") {
		t.Errorf("error contains the password: %v", err)
	}
}

func TestServerMessageIgnoresNonJSONAndTruncates(t *testing.T) {
	if got := serverMessage([]byte("<html>secret page</html>")); got != "" {
		t.Errorf("serverMessage(non-JSON) = %q, want empty", got)
	}
	long, _ := json.Marshal(map[string]string{"message": strings.Repeat("a", 500)})
	if got := serverMessage(long); len(got) > maxErrorLen+3 {
		t.Errorf("serverMessage not truncated: %d bytes", len(got))
	}
}
