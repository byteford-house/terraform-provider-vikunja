package provider

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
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

func providerConfig(t *testing.T, p *vikunjaProvider, endpoint, username, password *string) tfsdk.Config {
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
			"endpoint": val(endpoint), "username": val(username), "password": val(password),
		}),
	}
}

func configure(t *testing.T, endpoint, username, password *string) provider.ConfigureResponse {
	t.Helper()
	p := &vikunjaProvider{version: "test"}
	var resp provider.ConfigureResponse
	p.Configure(context.Background(), provider.ConfigureRequest{Config: providerConfig(t, p, endpoint, username, password)}, &resp)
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
	resp := configure(t, nil, nil, nil)
	text := diagText(resp)
	for _, want := range []string{"Missing Vikunja endpoint", "Missing Vikunja username", "Missing Vikunja password"} {
		if !strings.Contains(text, want) {
			t.Errorf("diagnostics lack %q:\n%s", want, text)
		}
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
	if !resp.Schema.Attributes["password"].IsSensitive() {
		t.Error("password must be sensitive")
	}
	for _, name := range []string{"endpoint", "username"} {
		if resp.Schema.Attributes[name].IsSensitive() {
			t.Errorf("%s is not a secret and should not be sensitive", name)
		}
	}
}
