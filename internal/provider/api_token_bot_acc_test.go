package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// testAccBotToken is what the bot-mode token test needs to know about the
// token it checks.
type testAccBotToken struct {
	token, id, botID *string
}

// testAccCheckBotTokenWorks proves, for the token of a bot:
//   - GET /api/v1/projects with it answers 200 (it is a working credential),
//   - GET /api/v1/user (in the permission set too) answers with the bot's user
//     name: it acts as the bot, not as the owner,
//   - GET /api/v1/labels, a route outside the permission set, answers 401 or
//     403 (the permission set limits it),
//   - the token is listed under the bot (GET /api/v2/tokens?owner_id=<bot>)
//     and not under the owner (GET /api/v1/tokens and GET /api/v2/tokens of
//     the provider's own login).
func testAccCheckBotTokenWorks(tk testAccBotToken, botUsername string, t *testing.T) resource.TestCheckFunc {
	return func(*terraform.State) error {
		status, _, err := testAccCall(http.MethodGet, "/api/v1/projects", *tk.token, nil)
		if err != nil {
			return err
		}
		t.Logf("GET /api/v1/projects with the bot token: HTTP %d", status)
		if status != http.StatusOK {
			return fmt.Errorf("GET /api/v1/projects with the bot token: HTTP %d, want 200", status)
		}

		status, body, err := testAccCall(http.MethodGet, "/api/v1/user", *tk.token, nil)
		if err != nil {
			return err
		}
		var user struct {
			Username string `json:"username"`
		}
		_ = json.Unmarshal(body, &user)
		if status != http.StatusOK || user.Username != botUsername {
			return fmt.Errorf("GET /api/v1/user with the bot token: HTTP %d, user %q; want 200 and %q", status, user.Username, botUsername)
		}

		status, _, err = testAccCall(http.MethodGet, "/api/v1/labels", *tk.token, nil)
		if err != nil {
			return err
		}
		t.Logf("GET /api/v1/labels (outside the permission set) with the bot token: HTTP %d", status)
		if status != http.StatusUnauthorized && status != http.StatusForbidden {
			return fmt.Errorf("GET /api/v1/labels with the bot token: HTTP %d, want 401 or 403", status)
		}

		tokenID, err := strconv.ParseInt(*tk.id, 10, 64)
		if err != nil {
			return err
		}
		botID, err := strconv.ParseInt(*tk.botID, 10, 64)
		if err != nil {
			return err
		}
		api, err := testAccV2()
		if err != nil {
			return err
		}
		under, err := api.botTokenExists(context.Background(), botID, tokenID)
		if err != nil {
			return err
		}
		if !under {
			return fmt.Errorf("token %d is not listed under bot %d", tokenID, botID)
		}
		// The owner's own lists, v1 and v2, do not have it.
		c, err := testAccClient()
		if err != nil {
			return err
		}
		if own, err := tokenExists(context.Background(), c, tokenID); err != nil || own {
			return fmt.Errorf("token %d in GET /api/v1/tokens of the owner: %v, %v; want absent", tokenID, own, err)
		}
		own, _, _, err := listV2(context.Background(), api, "/tokens", nil, func(t botToken) bool { return t.ID == tokenID })
		if err != nil || own {
			return fmt.Errorf("token %d in GET /api/v2/tokens of the owner: %v, %v; want absent", tokenID, own, err)
		}
		return nil
	}
}

// testAccCheckBotTokenGone passes when the token is refused with 401 and is
// no longer listed under the bot.
func testAccCheckBotTokenGone(token, id, botID *string, t *testing.T) resource.TestCheckFunc {
	return func(*terraform.State) error {
		status, _, err := testAccCall(http.MethodGet, "/api/v1/projects", *token, nil)
		if err != nil {
			return err
		}
		t.Logf("GET /api/v1/projects with a replaced or deleted bot token: HTTP %d", status)
		if status != http.StatusUnauthorized {
			return fmt.Errorf("GET /api/v1/projects with the old token: HTTP %d, want 401", status)
		}
		tokenID, err := strconv.ParseInt(*id, 10, 64)
		if err != nil {
			return err
		}
		bot, err := strconv.ParseInt(*botID, 10, 64)
		if err != nil {
			return err
		}
		api, err := testAccV2()
		if err != nil {
			return err
		}
		if listed, err := api.botTokenExists(context.Background(), bot, tokenID); err != nil || listed {
			return fmt.Errorf("token %d under bot %d after it was replaced or deleted: %v, %v; want absent", tokenID, bot, listed, err)
		}
		return nil
	}
}

func TestAccAPITokenForBot(t *testing.T) {
	const tokenName, botName = "vikunja_api_token.test", "vikunja_bot_user.bot"
	suffix := testAccSuffix(t)
	username := "bot-tfacc-tk-" + suffix
	// The permission set: list projects, and read who the token is (GET /user).
	group, permission := testAccRoutePermission(t, http.MethodGet, apiPath+"/projects")
	userGroup, userPermission := testAccRoutePermission(t, http.MethodGet, apiPath+"/user")

	config := func(title, expires string) string {
		return fmt.Sprintf(`
resource "vikunja_bot_user" "bot" {
  username = %q
}

resource "vikunja_api_token" "test" {
  bot_id      = vikunja_bot_user.bot.id
  title       = %q
  permissions = { %q = [%q], %q = [%q] }
  expires_at  = %q
}
`, username, title, group, permission, userGroup, userPermission, expires)
	}

	var id, token, botID, firstID, firstToken string
	tk := testAccBotToken{token: &token, id: &id, botID: &botID}
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		// After destroy the last token is refused and the bot is gone.
		CheckDestroy: resource.ComposeTestCheckFunc(
			testAccCheckBotsDestroyed,
			func(s *terraform.State) error { return testAccCheckBotTokenGone(&token, &id, &botID, t)(s) },
		),
		Steps: []resource.TestStep{
			{
				Config: config("tfacc bot token", "2098-01-02T03:04:05Z"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet(tokenName, "id"),
					resource.TestCheckResourceAttrPair(tokenName, "bot_id", botName, "id"),
					resource.TestCheckNoResourceAttr(tokenName, "username"),
					resource.TestCheckNoResourceAttr(tokenName, "password"),
					resource.TestCheckResourceAttr(tokenName, "title", "tfacc bot token"),
					resource.TestCheckResourceAttrSet(tokenName, "token"),
					testAccCapture(&id, tokenName, "id"),
					testAccCapture(&token, tokenName, "token"),
					testAccCapture(&botID, botName, "id"),
					testAccCheckBotTokenWorks(tk, username, t),
				),
			},
			{
				// The second plan shows no diff, although the API never shows
				// the token again.
				Config:   config("tfacc bot token", "2098-01-02T03:04:05Z"),
				PlanOnly: true,
			},
			{
				// Vikunja cannot change a token: a new title replaces it, and
				// the first token is revoked. (The test library has no
				// -replace flag; a changed argument replaces the same way.)
				PreConfig: func() { firstID, firstToken = id, token },
				Config:    config("tfacc bot token 2", "2099-12-31T23:59:59Z"),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(tokenName, plancheck.ResourceActionReplace),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(tokenName, "title", "tfacc bot token 2"),
					resource.TestCheckResourceAttr(tokenName, "expires_at", "2099-12-31T23:59:59Z"),
					testAccCapture(&id, tokenName, "id"),
					testAccCapture(&token, tokenName, "token"),
					testAccAttrDiffers(tokenName, "id", &firstID),
					testAccAttrDiffers(tokenName, "token", &firstToken),
					testAccCheckBotTokenWorks(tk, username, t),
					testAccCheckBotTokenGone(&firstToken, &firstID, &botID, t),
				),
			},
			{
				Config:   config("tfacc bot token 2", "2099-12-31T23:59:59Z"),
				PlanOnly: true,
			},
		},
	})
}

// Exactly one of the two modes, at plan time.
func TestAccAPITokenModesAreExclusive(t *testing.T) {
	testAccSuffix(t) // skips unless the acceptance tests are on
	both := `
resource "vikunja_api_token" "test" {
  bot_id      = 1
  username    = "someone"
  password    = "not-a-password"
  title       = "x"
  permissions = { projects = ["read_all"] }
  expires_at  = "2098-01-02T03:04:05Z"
}
`
	neither := `
resource "vikunja_api_token" "test" {
  title       = "x"
  permissions = { projects = ["read_all"] }
  expires_at  = "2098-01-02T03:04:05Z"
}
`
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: both, PlanOnly: true, ExpectError: regexp.MustCompile(`Conflicting\s+token\s+modes`)},
			{Config: neither, PlanOnly: true, ExpectError: regexp.MustCompile(`Missing\s+token\s+mode`)},
		},
	})
}

// What the provider's own credential has to be. The routes of the bot feature
// are called with the login of the provider's user (the control: they are
// served, and the container has no Pro licence) and with an API token that has
// EVERY permission of GET /routes of the same user. The provider is then run
// with that token as api_token and fails with the hint. The statuses are in
// the -v log and in the README.
func TestAccBotRoutesNeedALogin(t *testing.T) {
	suffix := testAccSuffix(t)
	ctx := context.Background()
	base, err := apiURL(os.Getenv(envEndpoint))
	if err != nil {
		t.Fatal(err)
	}
	jwt, err := login(ctx, &http.Client{Timeout: requestTimeout}, base, os.Getenv(envUsername), os.Getenv(envPassword))
	if err != nil {
		t.Fatal(err)
	}

	// An API token with every route-group permission there is.
	perms := map[string][]string{}
	for group, routes := range testAccRoutes(t) {
		for permission := range routes {
			perms[group] = append(perms[group], permission)
		}
	}
	status, body, err := testAccCall(http.MethodPut, "/api/v1/tokens", jwt, map[string]any{"title": "tfacc every permission", "expires_at": testAccTokenExpiry, "permissions": perms})
	if err != nil {
		t.Fatal(err)
	}
	var made struct {
		ID    int    `json:"id"`
		Token string `json:"token"`
	}
	_ = json.Unmarshal(body, &made)
	if status != http.StatusCreated || made.Token == "" {
		t.Fatalf("making the token with every permission: HTTP %d", status)
	}
	t.Cleanup(func() { _, _, _ = testAccCall(http.MethodDelete, "/api/v1/tokens/"+strconv.Itoa(made.ID), jwt, nil) })
	t.Logf("the API token has %d route groups", len(perms))

	// A bot made with the login, for the calls that need one.
	status, body, err = testAccCall(http.MethodPost, "/api/v2/user/bots", jwt, map[string]any{"username": "bot-tfacc-ctl-" + suffix})
	if err != nil {
		t.Fatal(err)
	}
	var bot struct {
		ID int `json:"id"`
	}
	_ = json.Unmarshal(body, &bot)
	t.Logf("POST /api/v2/user/bots with the login: HTTP %d", status)
	if status != http.StatusCreated || bot.ID == 0 {
		t.Fatalf("POST /api/v2/user/bots with the login: HTTP %d: %s", status, v2Message(body))
	}
	t.Cleanup(func() {
		_, _, _ = testAccCall(http.MethodDelete, "/api/v2/user/bots/"+strconv.Itoa(bot.ID), jwt, nil)
	})

	calls := []struct {
		name, method, path string
		body               any
	}{
		{"GET /api/v2/user/bots", http.MethodGet, "/api/v2/user/bots", nil},
		{"GET /api/v2/user/bots/{bot}", http.MethodGet, "/api/v2/user/bots/" + strconv.Itoa(bot.ID), nil},
		{"POST /api/v2/user/bots", http.MethodPost, "/api/v2/user/bots", map[string]any{"username": "bot-tfacc-%s-" + suffix}},
		{"GET /api/v2/tokens?owner_id=", http.MethodGet, "/api/v2/tokens?owner_id=" + strconv.Itoa(bot.ID), nil},
		{"POST /api/v2/tokens (owner_id)", http.MethodPost, "/api/v2/tokens", map[string]any{
			"title": "tfacc", "expires_at": testAccTokenExpiry, "owner_id": bot.ID, "permissions": map[string][]string{"projects": {"read_all"}}}},
	}
	for i, call := range calls {
		withBody := func(who string) any {
			m, ok := call.body.(map[string]any)
			if !ok || m["username"] == nil {
				return call.body
			}
			return map[string]any{"username": fmt.Sprintf(m["username"].(string), who)}
		}
		loginStatus, _, err := testAccCall(call.method, call.path, jwt, withBody("login"))
		if err != nil {
			t.Fatal(err)
		}
		tokenStatus, _, err := testAccCall(call.method, call.path, made.Token, withBody("token"))
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("%-32s login: HTTP %d, API token with every permission: HTTP %d", call.name, loginStatus, tokenStatus)
		if loginStatus/100 != 2 {
			t.Errorf("call %d, %s with the login: HTTP %d, want 2xx", i, call.name, loginStatus)
		}
		if tokenStatus != http.StatusUnauthorized && tokenStatus != http.StatusForbidden {
			t.Errorf("call %d, %s with the API token: HTTP %d, want 401 or 403", i, call.name, tokenStatus)
		}
	}

	// The provider itself, with that token as its credential.
	for _, name := range []string{envUsername, envPassword, envAPIToken} {
		t.Setenv(name, "")
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: fmt.Sprintf(`
provider "vikunja" {
  api_token = %q
}

resource "vikunja_bot_user" "x" {
  username = "bot-tfacc-prov-%s"
}
`, made.Token, suffix),
			ExpectError: regexp.MustCompile(`(?s)Creating\s+bot\s+user\s+failed.*HTTP\s+40[13].*logged-in`),
		}},
	})
}
