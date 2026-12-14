package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// The vikunja_api_token acceptance test runs against the throwaway container.
// The bot user is made through POST /register (it has a password and can log
// in); vikunja_user needs a Pro licence and is covered by the unit tests only.

// testAccRoute is one entry of GET /routes: {"<group>": {"<permission>": {"path": ..., "method": ...}}}.
type testAccRoute struct {
	Path   string `json:"path"`
	Method string `json:"method"`
}

// testAccRoutes asks the container for the routes an API token can be given.
func testAccRoutes(t *testing.T) map[string]map[string]testAccRoute {
	t.Helper()
	// /routes is not in the generated client (the provider has no use for it),
	// so ask for it with a plain request carrying the admin's JWT.
	base, err := apiURL(os.Getenv(envEndpoint))
	if err != nil {
		t.Fatal(err)
	}
	hc := &http.Client{Timeout: requestTimeout}
	jwt, err := login(context.Background(), hc, base, os.Getenv(envUsername), os.Getenv(envPassword))
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest(http.MethodGet, base+"/routes", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+jwt)
	resp, err := hc.Do(req)
	if err != nil {
		t.Fatalf("GET /routes: %s", scrub(err.Error(), jwt))
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /routes: HTTP %d", resp.StatusCode)
	}
	var routes map[string]map[string]testAccRoute
	if err := json.NewDecoder(resp.Body).Decode(&routes); err != nil {
		t.Fatalf("GET /routes: unexpected shape: %v", err)
	}
	return routes
}

// testAccRoutePermission looks up the permission that GET /routes of the
// container grants for one route, so that the test does not guess a key. It
// returns the route group and the permission name.
func testAccRoutePermission(t *testing.T, method, routePath string) (group, permission string) {
	t.Helper()
	routes := testAccRoutes(t)
	for g, perms := range routes {
		for p, route := range perms {
			if route.Method == method && route.Path == routePath {
				return g, p
			}
		}
	}
	t.Fatalf("GET /routes lists no %s %s (%d groups)", method, routePath, len(routes))
	return "", ""
}

// testAccTokenStatus returns the HTTP status of GET /user with the token as a
// Bearer token, and the user name it answers with (200 only).
func testAccTokenStatus(token string) (int, string, error) {
	base, err := apiURL(os.Getenv(envEndpoint))
	if err != nil {
		return 0, "", err
	}
	req, err := http.NewRequest(http.MethodGet, base+"/user", nil)
	if err != nil {
		return 0, "", err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := (&http.Client{Timeout: requestTimeout}).Do(req)
	if err != nil {
		return 0, "", fmt.Errorf("GET /user: %s", scrub(err.Error(), token))
	}
	defer resp.Body.Close()
	var user struct {
		Username string `json:"username"`
	}
	if resp.StatusCode == http.StatusOK {
		if err := json.NewDecoder(resp.Body).Decode(&user); err != nil {
			return 0, "", fmt.Errorf("GET /user: %v", err)
		}
	}
	return resp.StatusCode, user.Username, nil
}

// testAccCheckTokenWorks passes when the token is accepted by GET /user and
// answers with the given user.
func testAccCheckTokenWorks(token *string, username string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		status, got, err := testAccTokenStatus(*token)
		if err != nil {
			return err
		}
		if status != http.StatusOK || got != username {
			return fmt.Errorf("GET /user with the token: HTTP %d, user %q; want HTTP 200, user %q", status, got, username)
		}
		return nil
	}
}

// testAccCheckTokenGone passes when the token is rejected with HTTP 401 and
// the user's own list of tokens (GET /tokens) no longer has the id.
func testAccCheckTokenGone(token, id *string, username, password string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		status, _, err := testAccTokenStatus(*token)
		if err != nil {
			return err
		}
		if status != http.StatusUnauthorized {
			return fmt.Errorf("GET /user with the deleted token: HTTP %d, want 401", status)
		}
		tokenID, err := strconv.ParseInt(*id, 10, 64)
		if err != nil {
			return err
		}
		c, err := testAccClient()
		if err != nil {
			return err
		}
		uc, err := loginAs(context.Background(), c, username, password)
		if err != nil {
			return err
		}
		exists, err := tokenExists(context.Background(), uc, tokenID)
		if err != nil {
			return err
		}
		if exists {
			return fmt.Errorf("token %d is still in GET /tokens of %s", tokenID, username)
		}
		return nil
	}
}

func TestAccAPITokenResource(t *testing.T) {
	const name = "vikunja_api_token.test"
	username, password := testAccRegisterUserWithPassword(t)
	group, permission := testAccRoutePermission(t, http.MethodGet, apiPath+"/user")

	config := func(title, expires string) string {
		return fmt.Sprintf(`
resource "vikunja_api_token" "test" {
  username    = %q
  password    = %q
  title       = %q
  permissions = { %q = [%q] }
  expires_at  = %q
}
`, username, password, title, group, permission, expires)
	}
	var id, token, firstID, firstToken string
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		// After destroy the last token is rejected and gone from the list.
		CheckDestroy: func(s *terraform.State) error {
			return testAccCheckTokenGone(&token, &id, username, password)(s)
		},
		Steps: []resource.TestStep{
			{
				Config: config("tfacc token", "2098-01-02T03:04:05Z"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet(name, "id"),
					resource.TestCheckResourceAttr(name, "username", username),
					resource.TestCheckResourceAttr(name, "title", "tfacc token"),
					resource.TestCheckResourceAttr(name, "permissions.%", "1"),
					resource.TestCheckResourceAttrSet(name, "token"),
					testAccCapture(&id, name, "id"),
					testAccCapture(&token, name, "token"),
					// The token works for the bot user.
					testAccCheckTokenWorks(&token, username),
				),
			},
			{
				// The second plan shows no diff, although the API never shows
				// the token again.
				Config:   config("tfacc token", "2098-01-02T03:04:05Z"),
				PlanOnly: true,
			},
			{
				// Vikunja cannot change a token: a new title and expiry
				// replace it. The first token is revoked.
				PreConfig: func() { firstID, firstToken = id, token },
				Config:    config("tfacc token 2", "2099-12-31T23:59:59Z"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(name, "title", "tfacc token 2"),
					resource.TestCheckResourceAttr(name, "expires_at", "2099-12-31T23:59:59Z"),
					testAccCapture(&id, name, "id"),
					testAccCapture(&token, name, "token"),
					testAccAttrDiffers(name, "id", &firstID),
					testAccAttrDiffers(name, "token", &firstToken),
					testAccCheckTokenWorks(&token, username),
					testAccCheckTokenGone(&firstToken, &firstID, username, password),
				),
			},
			{
				Config:   config("tfacc token 2", "2099-12-31T23:59:59Z"),
				PlanOnly: true,
			},
		},
	})
}
