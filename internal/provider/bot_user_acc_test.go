package provider

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// The acceptance tests of vikunja_bot_user and of vikunja_api_token in bot
// mode run against the throwaway container, which has no Vikunja Pro licence:
// they are the proof that bots and bot tokens work without one. The provider
// logs in as the container's user (VIKUNJA_USERNAME and VIKUNJA_PASSWORD),
// the owner of every bot made here.

// testAccSuffix returns a random hex string for unique user names, and skips
// the test unless the acceptance tests are enabled.
func testAccSuffix(t *testing.T) string {
	t.Helper()
	if os.Getenv(resource.EnvTfAcc) == "" {
		t.Skipf("acceptance tests skipped unless %s is set", resource.EnvTfAcc)
	}
	testAccPreCheck(t)
	b := make([]byte, 6)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(b)
}

// testAccV2 returns the v2 client of the provider's own login.
func testAccV2() (*v2API, error) {
	c, err := testAccClient()
	if err != nil {
		return nil, err
	}
	return newV2API(c)
}

// testAccCall sends one request to the container (path from the instance root,
// for example "/api/v1/projects") with an optional Bearer token and JSON body,
// and returns the HTTP status and the body.
func testAccCall(method, path, bearer string, body any) (int, []byte, error) {
	base, err := apiURL(os.Getenv(envEndpoint))
	if err != nil {
		return 0, nil, err
	}
	var rd io.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		rd = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, strings.TrimSuffix(base, apiPath)+path, rd)
	if err != nil {
		return 0, nil, err
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := (&http.Client{Timeout: requestTimeout}).Do(req)
	if err != nil {
		return 0, nil, fmt.Errorf("%s %s: %s", method, path, scrub(err.Error(), bearer))
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, raw, nil
}

// testAccCheckBotOnServer passes when the bot with the id (a pointer, so that
// an earlier step can fill it) has the user name and status on the server.
func testAccCheckBotOnServer(id *string, username string, disabled bool) resource.TestCheckFunc {
	return func(*terraform.State) error {
		n, err := strconv.ParseInt(*id, 10, 64)
		if err != nil {
			return err
		}
		api, err := testAccV2()
		if err != nil {
			return err
		}
		b, err := api.getBot(context.Background(), n)
		if err != nil {
			return err
		}
		if b == nil {
			return fmt.Errorf("bot %d is not on the server", n)
		}
		if b.Username != username || (b.Status == botStatusDisabled) != disabled || b.BotOwnerID == 0 {
			return fmt.Errorf("bot %d on the server: %+v; want user name %q, disabled %v and an owner", n, *b, username, disabled)
		}
		return nil
	}
}

// testAccCheckBotsDestroyed passes when no vikunja_bot_user of the state is
// left on the server.
func testAccCheckBotsDestroyed(s *terraform.State) error {
	api, err := testAccV2()
	if err != nil {
		return err
	}
	for _, rs := range s.RootModule().Resources {
		if rs.Type != "vikunja_bot_user" {
			continue
		}
		id, err := strconv.ParseInt(rs.Primary.ID, 10, 64)
		if err != nil {
			return err
		}
		b, err := api.getBot(context.Background(), id)
		if err != nil {
			return err
		}
		if b != nil {
			return fmt.Errorf("bot %d still exists", id)
		}
	}
	return nil
}

func TestAccBotUserResource(t *testing.T) {
	const name = "vikunja_bot_user.test"
	suffix := testAccSuffix(t)
	first, renamed := "bot-tfacc-"+suffix, "bot-tfacc-"+suffix+"-renamed"

	config := func(username, botName string, disabled bool) string {
		return fmt.Sprintf(`
resource "vikunja_bot_user" "test" {
  username = %q
  name     = %q
  disabled = %t
}
`, username, botName, disabled)
	}
	var id string
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckBotsDestroyed,
		Steps: []resource.TestStep{
			{
				// A user name without the prefix fails at plan time, before
				// anything is sent.
				Config:      config("alice-"+suffix, "Not a bot", false),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`(?s)Invalid\s+bot\s+user\s+name.*must\s+start\s+with`),
			},
			{
				Config: config(first, "Acc bot", false),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet(name, "id"),
					resource.TestCheckResourceAttrSet(name, "owner_id"),
					resource.TestCheckResourceAttr(name, "username", first),
					resource.TestCheckResourceAttr(name, "name", "Acc bot"),
					resource.TestCheckResourceAttr(name, "disabled", "false"),
					testAccCapture(&id, name, "id"),
					testAccCheckBotOnServer(&id, first, false),
				),
			},
			{
				// The second plan shows no diff.
				Config:   config(first, "Acc bot", false),
				PlanOnly: true,
			},
			{ResourceName: name, ImportState: true, ImportStateVerify: true},
			{
				// User name, name and status change in place: the id stays.
				Config: config(renamed, "Renamed bot", true),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(name, plancheck.ResourceActionUpdate),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrPtr(name, "id", &id),
					resource.TestCheckResourceAttr(name, "username", renamed),
					resource.TestCheckResourceAttr(name, "name", "Renamed bot"),
					resource.TestCheckResourceAttr(name, "disabled", "true"),
					testAccCheckBotOnServer(&id, renamed, true),
				),
			},
			{ResourceName: name, ImportState: true, ImportStateVerify: true},
			{
				// Back to active, in place again.
				Config: config(renamed, "Renamed bot", false),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(name, plancheck.ResourceActionUpdate),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrPtr(name, "id", &id),
					testAccCheckBotOnServer(&id, renamed, false),
				),
			},
			{
				ResourceName:  name,
				ImportState:   true,
				ImportStateId: "not-a-number",
				ExpectError:   regexp.MustCompile(`Invalid import id`),
			},
		},
	})
}
