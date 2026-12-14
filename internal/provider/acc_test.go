package provider

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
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

// testAccRegisterUser registers a new user through POST /register (the test
// container enables registration) and returns its user name. The password is
// random and thrown away: the tests only need the user to exist, so that it
// can be added to a team. Use testAccRegisterUserWithPassword when the test
// has to log in as the user.
func testAccRegisterUser(t *testing.T) string {
	t.Helper()
	name, _ := testAccRegisterUserWithPassword(t)
	return name
}

// testAccRegisterUserWithPassword registers a new user like testAccRegisterUser
// and also returns its random password.
func testAccRegisterUserWithPassword(t *testing.T) (name, password string) {
	t.Helper()
	if os.Getenv(resource.EnvTfAcc) == "" {
		t.Skipf("acceptance tests skipped unless %s is set", resource.EnvTfAcc)
	}
	testAccPreCheck(t)
	random := make([]byte, 8)
	if _, err := rand.Read(random); err != nil {
		t.Fatal(err)
	}
	name = "tfacc" + hex.EncodeToString(random)
	pw := make([]byte, 16)
	if _, err := rand.Read(pw); err != nil {
		t.Fatal(err)
	}
	password = hex.EncodeToString(pw)
	body, _ := json.Marshal(map[string]string{"username": name, "email": name + "@example.com", "password": password})
	base, err := apiURL(os.Getenv(envEndpoint))
	if err != nil {
		t.Fatal(err)
	}
	hc := &http.Client{Timeout: requestTimeout}
	resp, err := hc.Post(base+"/register", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("registering %s: %v", name, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		t.Fatalf("registering %s: HTTP %d", name, resp.StatusCode)
	}
	return name, password
}

// testAccCapture stores an attribute of a resource in dst for a later step.
func testAccCapture(dst *string, name, attr string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		rs, ok := s.RootModule().Resources[name]
		if !ok {
			return fmt.Errorf("%s is not in the state", name)
		}
		*dst = rs.Primary.Attributes[attr]
		return nil
	}
}

// testAccAttrDiffers passes when the attribute is set and is not prev: the
// resource was replaced.
func testAccAttrDiffers(name, attr string, prev *string) resource.TestCheckFunc {
	return resource.TestCheckResourceAttrWith(name, attr, func(v string) error {
		if v == "" || v == *prev {
			return fmt.Errorf("%s.%s is %q, expected a new value (previous %q)", name, attr, v, *prev)
		}
		return nil
	})
}
