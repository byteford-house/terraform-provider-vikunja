package provider

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/byteford-house/terraform-provider-vikunja/internal/client"
)

const (
	testPassword = "correct horse battery staple"
	// testJWT has the shape of a JWT; it is not a real token.
	testJWT = "eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.eyJpZCI6MX0.c2lnbmF0dXJl"
)

// fakeVikunja serves POST /api/v1/login for one user. A wrong password gets
// the nastiest answer we can think of: a message that echoes the password and
// a JWT. Other requests go to next, if set.
func fakeVikunja(t *testing.T, next http.HandlerFunc) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/login" {
			if next == nil {
				http.NotFound(w, r)
				return
			}
			next(w, r)
			return
		}
		var body struct{ Username, Password string }
		_ = json.NewDecoder(r.Body).Decode(&body)
		w.Header().Set("Content-Type", "application/json")
		if r.Method != http.MethodPost || body.Username != "admin" || body.Password != testPassword {
			w.WriteHeader(http.StatusPreconditionFailed)
			_ = json.NewEncoder(w).Encode(map[string]string{
				"message": "Wrong username or password. got password " + body.Password + " token " + testJWT,
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"token": testJWT})
	}))
	t.Cleanup(srv.Close)
	return srv
}

func providerConfig(t *testing.T, p *vikunjaProvider, endpoint, username, password, apiToken *string) tfsdk.Config {
	t.Helper()
	ctx := context.Background()
	var sresp provider.SchemaResponse
	p.Schema(ctx, provider.SchemaRequest{}, &sresp)
	objType := sresp.Schema.Type().TerraformType(ctx).(tftypes.Object)
	val := func(s *string) tftypes.Value {
		if s == nil {
			return tftypes.NewValue(tftypes.String, nil)
		}
		return tftypes.NewValue(tftypes.String, *s)
	}
	return tfsdk.Config{
		Schema: sresp.Schema,
		Raw: tftypes.NewValue(objType, map[string]tftypes.Value{
			"endpoint": val(endpoint), "username": val(username), "password": val(password), "api_token": val(apiToken),
		}),
	}
}

func configure(t *testing.T, endpoint, username, password *string) provider.ConfigureResponse {
	t.Helper()
	return configureWithToken(t, endpoint, username, password, nil)
}

func configureWithToken(t *testing.T, endpoint, username, password, apiToken *string) provider.ConfigureResponse {
	t.Helper()
	p := &vikunjaProvider{version: "test"}
	var resp provider.ConfigureResponse
	p.Configure(context.Background(), provider.ConfigureRequest{Config: providerConfig(t, p, endpoint, username, password, apiToken)}, &resp)
	return resp
}

func diagText(resp provider.ConfigureResponse) string {
	var b strings.Builder
	for _, d := range resp.Diagnostics {
		b.WriteString(d.Summary() + "\n" + d.Detail() + "\n")
	}
	return b.String()
}

func ptr(s string) *string { return &s }

func TestConfigureBadPasswordLeaksNothing(t *testing.T) {
	srv := fakeVikunja(t, nil)
	resp := configure(t, ptr(srv.URL), ptr("admin"), ptr("not "+testPassword))

	if !resp.Diagnostics.HasError() {
		t.Fatal("expected a diagnostic for a bad password")
	}
	text := diagText(resp)
	if !strings.Contains(text, "login failed") {
		t.Errorf("diagnostic does not say the login failed:\n%s", text)
	}
	for _, secret := range []string{"not " + testPassword, testPassword, testJWT, "eyJ"} {
		if strings.Contains(text, secret) {
			t.Errorf("diagnostic contains %q:\n%s", secret, text)
		}
	}
	if resp.ResourceData != nil || resp.DataSourceData != nil {
		t.Error("a failed login must not hand out a client")
	}
}

func TestConfigureSendsBearerToken(t *testing.T) {
	var gotAuth string
	srv := fakeVikunja(t, func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id": 7, "title": "x"}`))
	})
	resp := configure(t, ptr(srv.URL), ptr("admin"), ptr(testPassword))
	if resp.Diagnostics.HasError() {
		t.Fatalf("unexpected diagnostics: %s", diagText(resp))
	}
	c, ok := resp.ResourceData.(*client.ClientWithResponses)
	if !ok || resp.DataSourceData != resp.ResourceData {
		t.Fatalf("ResourceData = %T, want the shared *client.ClientWithResponses", resp.ResourceData)
	}
	if _, err := c.GetProjectWithResponse(context.Background(), 7); err != nil {
		t.Fatal(err)
	}
	if gotAuth != "Bearer "+testJWT {
		t.Errorf("Authorization header = %q, want Bearer token", gotAuth)
	}
}

func TestConfigureReadsEnvironment(t *testing.T) {
	srv := fakeVikunja(t, nil)
	t.Setenv(envEndpoint, srv.URL)
	t.Setenv(envUsername, "admin")
	t.Setenv(envPassword, testPassword)
	t.Setenv(envAPIToken, "")
	resp := configure(t, nil, nil, nil)
	if resp.Diagnostics.HasError() {
		t.Fatalf("unexpected diagnostics: %s", diagText(resp))
	}
	if resp.ResourceData == nil {
		t.Error("no client configured from the environment")
	}
}

func TestConfigureMissingSettings(t *testing.T) {
	t.Setenv(envEndpoint, "")
	t.Setenv(envUsername, "")
	t.Setenv(envPassword, "")
	t.Setenv(envAPIToken, "")
	resp := configure(t, nil, nil, nil)
	text := diagText(resp)
	// Nothing set: one error that names both ways to authenticate.
	for _, want := range []string{
		"Missing Vikunja endpoint", "Missing Vikunja credentials",
		"api_token", envAPIToken, "username", "password", envUsername, envPassword,
	} {
		if !strings.Contains(text, want) {
			t.Errorf("diagnostics lack %q:\n%s", want, text)
		}
	}
}

func TestConfigureUsernameWithoutPassword(t *testing.T) {
	t.Setenv(envUsername, "")
	t.Setenv(envPassword, "")
	t.Setenv(envAPIToken, "")
	srv := fakeVikunja(t, nil)
	for _, tt := range []struct {
		name               string
		username, password *string
		want               string
	}{
		{"username only", ptr("admin"), nil, "Missing Vikunja password"},
		{"password only", nil, ptr(testPassword), "Missing Vikunja username"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			resp := configure(t, ptr(srv.URL), tt.username, tt.password)
			if text := diagText(resp); !strings.Contains(text, tt.want) {
				t.Errorf("diagnostics lack %q:\n%s", tt.want, text)
			}
			if resp.ResourceData != nil {
				t.Error("an incomplete login must not hand out a client")
			}
		})
	}
}

func TestConfigureRejectsEndpointWithCredentials(t *testing.T) {
	resp := configure(t, ptr("http://admin:"+testPassword+"@localhost:3456"), ptr("admin"), ptr(testPassword))
	if !resp.Diagnostics.HasError() {
		t.Fatal("expected an error for an endpoint with credentials")
	}
	if text := diagText(resp); strings.Contains(text, testPassword) {
		t.Errorf("diagnostic contains the password:\n%s", text)
	}
}

func TestPasswordIsSensitive(t *testing.T) {
	var resp provider.SchemaResponse
	(&vikunjaProvider{}).Schema(context.Background(), provider.SchemaRequest{}, &resp)
	for _, name := range []string{"password", "api_token"} {
		if !resp.Schema.Attributes[name].IsSensitive() {
			t.Errorf("%s must be sensitive", name)
		}
	}
	for _, name := range []string{"endpoint", "username"} {
		if resp.Schema.Attributes[name].IsSensitive() {
			t.Errorf("%s is not a secret and should not be sensitive", name)
		}
	}
	// Every way to authenticate is optional on its own: the provider
	// decides in Configure which one is used.
	for _, name := range []string{"username", "password", "api_token"} {
		if a := resp.Schema.Attributes[name]; !a.IsOptional() || a.IsRequired() {
			t.Errorf("%s must be optional", name)
		}
	}
}

// testAPIToken has the shape of a Vikunja API token ("tk_" and 40 hex
// digits); it is not a real token.
const testAPIToken = "tk_0123456789abcdef0123456789abcdef01234567"

// recordingVikunja answers every request with the handler and records
// "METHOD path" and the Authorization header of each one.
type recordingVikunja struct {
	*httptest.Server
	mu       sync.Mutex
	requests []string
	auth     []string
}

func newRecordingVikunja(t *testing.T, h http.HandlerFunc) *recordingVikunja {
	t.Helper()
	rec := &recordingVikunja{}
	rec.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.mu.Lock()
		rec.requests = append(rec.requests, r.Method+" "+r.URL.Path)
		rec.auth = append(rec.auth, r.Header.Get("Authorization"))
		rec.mu.Unlock()
		h(w, r)
	}))
	t.Cleanup(rec.Close)
	return rec
}

func (r *recordingVikunja) seen() ([]string, []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.requests...), append([]string(nil), r.auth...)
}

func noAmbientCredentials(t *testing.T) {
	t.Helper()
	for _, name := range []string{envEndpoint, envUsername, envPassword, envAPIToken} {
		t.Setenv(name, "")
	}
}

// With an API token the provider sends it as the Bearer token and never logs
// in: POST /login would fail for an OIDC-only instance.
func TestConfigureAPITokenSendsBearerAndSkipsLogin(t *testing.T) {
	for _, tt := range []struct {
		name      string
		configure func(t *testing.T, srvURL string) provider.ConfigureResponse
	}{
		{"attribute", func(t *testing.T, u string) provider.ConfigureResponse {
			return configureWithToken(t, ptr(u), nil, nil, ptr(testAPIToken))
		}},
		{"environment", func(t *testing.T, u string) provider.ConfigureResponse {
			t.Setenv(envAPIToken, testAPIToken)
			return configureWithToken(t, ptr(u), nil, nil, nil)
		}},
		{"environment with a trailing newline", func(t *testing.T, u string) provider.ConfigureResponse {
			t.Setenv(envAPIToken, testAPIToken+"\n")
			return configureWithToken(t, ptr(u), nil, nil, nil)
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			noAmbientCredentials(t)
			srv := newRecordingVikunja(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"id": 7, "title": "x"}`))
			})
			resp := tt.configure(t, srv.URL)
			if resp.Diagnostics.HasError() {
				t.Fatalf("unexpected diagnostics: %s", diagText(resp))
			}
			if reqs, _ := srv.seen(); len(reqs) != 0 {
				t.Fatalf("Configure sent %v; with an API token it must not call the server", reqs)
			}
			c, ok := resp.ResourceData.(*client.ClientWithResponses)
			if !ok || resp.DataSourceData != resp.ResourceData {
				t.Fatalf("ResourceData = %T, want the shared *client.ClientWithResponses", resp.ResourceData)
			}
			if _, err := c.GetProjectWithResponse(context.Background(), 7); err != nil {
				t.Fatal(err)
			}
			reqs, auths := srv.seen()
			if len(reqs) != 1 || reqs[0] != "GET /api/v1/projects/7" {
				t.Fatalf("requests = %v, want only GET /api/v1/projects/7 (no /api/v1/login)", reqs)
			}
			if auths[0] != "Bearer "+testAPIToken {
				t.Errorf("Authorization header = %q, want %q", auths[0], "Bearer "+testAPIToken)
			}
		})
	}
}

// The token and a login are two ways to the same thing. Setting both, from
// the configuration or the environment, is an error that names both options.
func TestConfigureAPITokenWithUsernameOrPasswordIsAnError(t *testing.T) {
	tests := []struct {
		name               string
		token              *string
		username, password *string
		env                map[string]string
	}{
		{name: "token and username", token: ptr(testAPIToken), username: ptr("admin")},
		{name: "token and password", token: ptr(testAPIToken), password: ptr(testPassword)},
		{name: "token, username and password", token: ptr(testAPIToken), username: ptr("admin"), password: ptr(testPassword)},
		{name: "token attribute and password variable", token: ptr(testAPIToken), env: map[string]string{envPassword: testPassword}},
		{name: "token variable and username attribute", username: ptr("admin"), env: map[string]string{envAPIToken: testAPIToken}},
		{name: "token and password variables", env: map[string]string{envAPIToken: testAPIToken, envPassword: testPassword}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			noAmbientCredentials(t)
			for k, v := range tt.env {
				t.Setenv(k, v)
			}
			srv := newRecordingVikunja(t, func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) })
			resp := configureWithToken(t, ptr(srv.URL), tt.username, tt.password, tt.token)
			if !resp.Diagnostics.HasError() {
				t.Fatal("expected an error for an API token together with a username or password")
			}
			text := diagText(resp)
			for _, want := range []string{"Conflicting Vikunja credentials", "api_token", "username", "password"} {
				if !strings.Contains(text, want) {
					t.Errorf("diagnostics lack %q:\n%s", want, text)
				}
			}
			for _, secret := range []string{testAPIToken, testPassword} {
				if strings.Contains(text, secret) {
					t.Errorf("diagnostic contains a secret %q:\n%s", secret, text)
				}
			}
			if reqs, _ := srv.seen(); len(reqs) != 0 {
				t.Errorf("a conflicting configuration must not call the server, got %v", reqs)
			}
			if resp.ResourceData != nil || resp.DataSourceData != nil {
				t.Error("a conflicting configuration must not hand out a client")
			}
		})
	}
}

func TestConfigureAPITokenMustBeKnown(t *testing.T) {
	noAmbientCredentials(t)
	p := &vikunjaProvider{version: "test"}
	ctx := context.Background()
	var sresp provider.SchemaResponse
	p.Schema(ctx, provider.SchemaRequest{}, &sresp)
	objType := sresp.Schema.Type().TerraformType(ctx).(tftypes.Object)
	null := tftypes.NewValue(tftypes.String, nil)
	cfg := tfsdk.Config{Schema: sresp.Schema, Raw: tftypes.NewValue(objType, map[string]tftypes.Value{
		"endpoint": tftypes.NewValue(tftypes.String, "http://localhost:3456"), "username": null, "password": null,
		"api_token": tftypes.NewValue(tftypes.String, tftypes.UnknownValue),
	})}
	var resp provider.ConfigureResponse
	p.Configure(ctx, provider.ConfigureRequest{Config: cfg}, &resp)
	if text := diagText(resp); !strings.Contains(text, "Unknown Vikunja api_token") {
		t.Errorf("diagnostics lack the unknown api_token error:\n%s", text)
	}
}

// A server that echoes the token (in a 401 message, or with the Authorization
// header it received) must not get it into a diagnostic, from Configure or
// from any resource that reports an API error.
func TestAPITokenNeverReachesADiagnostic(t *testing.T) {
	noAmbientCredentials(t)
	srv := newRecordingVikunja(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_ = json.NewEncoder(w).Encode(map[string]string{
			"message": "Invalid API token " + strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ") + " (" + r.Header.Get("Authorization") + ")",
		})
	})
	resp := configureWithToken(t, ptr(srv.URL), nil, nil, ptr(testAPIToken))
	if resp.Diagnostics.HasError() {
		t.Fatalf("unexpected diagnostics: %s", diagText(resp))
	}
	c := resp.ResourceData.(*client.ClientWithResponses)

	h := newHarness(t, NewProjectResource(), c)
	_, diags := h.read(h.object(map[string]any{"id": 7, "title": "x"}))
	if diags == "" {
		t.Fatal("expected a diagnostic for the 401 answer")
	}
	if !strings.Contains(diags, "HTTP 401") {
		t.Errorf("diagnostic lacks the status:\n%s", diags)
	}
	if strings.Contains(diags, testAPIToken) || strings.Contains(diags, "tk_") {
		t.Errorf("diagnostic contains the API token:\n%s", diags)
	}

	// A host that does not answer: the transport error must not carry the token either.
	srv.Close()
	_, diags = h.read(h.object(map[string]any{"id": 7, "title": "x"}))
	if diags == "" || strings.Contains(diags, testAPIToken) {
		t.Errorf("diagnostic for an unreachable server = %q, want an error without the token", diags)
	}
}
