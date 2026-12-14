package provider

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/byteford-house/terraform-provider-vikunja/internal/client"
)

// Acceptance tests need a throwaway Vikunja instance. `make testacc` starts
// one in Docker and sets VIKUNJA_ENDPOINT, VIKUNJA_USERNAME and
// VIKUNJA_PASSWORD; they are skipped unless TF_ACC is set.

var testAccProtoV6ProviderFactories = map[string]func() (tfprotov6.ProviderServer, error){
	"vikunja": providerserver.NewProtocol6WithError(New("test")()),
}

// testAccPreCheck refuses to run against anything but a local instance, so a
// stray environment can never point the tests at a real server.
func testAccPreCheck(t *testing.T) {
	t.Helper()
	for _, name := range []string{envEndpoint, envUsername, envPassword} {
		if os.Getenv(name) == "" {
			t.Fatalf("%s must be set (run `make testacc`)", name)
		}
	}
	u, err := url.Parse(os.Getenv(envEndpoint))
	if err != nil {
		t.Fatalf("%s is not a URL: %v", envEndpoint, err)
	}
	switch u.Hostname() {
	case "localhost", "127.0.0.1", "::1":
	default:
		t.Fatalf("acceptance tests only run against a local instance, not %q", u.Hostname())
	}
}

// testAccClient logs in with the environment's credentials.
func testAccClient() (*client.ClientWithResponses, error) {
	base, err := apiURL(os.Getenv(envEndpoint))
	if err != nil {
		return nil, err
	}
	hc := &http.Client{Timeout: requestTimeout}
	token, err := login(context.Background(), hc, base, os.Getenv(envUsername), os.Getenv(envPassword))
	if err != nil {
		return nil, err
	}
	return newAPIClient(hc, base, token)
}

// testAccCheckProjectDestroyed passes when every vikunja_project in the state
// is gone or in Vikunja's trash.
func testAccCheckProjectDestroyed(s *terraform.State) error {
	c, err := testAccClient()
	if err != nil {
		return err
	}
	for _, rs := range s.RootModule().Resources {
		if rs.Type != "vikunja_project" {
			continue
		}
		id, err := strconv.ParseInt(rs.Primary.ID, 10, 64)
		if err != nil {
			return err
		}
		p, err := getProject(context.Background(), c, id)
		if err != nil {
			return err
		}
		if p != nil {
			return fmt.Errorf("project %d still exists", id)
		}
	}
	return nil
}
