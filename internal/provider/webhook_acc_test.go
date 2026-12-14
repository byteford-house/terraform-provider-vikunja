package provider

import (
	"context"
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

const testAccWebhookProject = `
resource "vikunja_project" "test" {
  title = "tfacc webhook"
}
`

func testAccWebhookConfig(events, target string) string {
	return testAccWebhookProject + fmt.Sprintf(`
resource "vikunja_project_webhook" "test" {
  project_id          = vikunja_project.test.id
  target_url          = %q
  events              = [%s]
  secret              = "tfacc-signing-secret"
  basic_auth_user     = "tfacc-hook"
  basic_auth_password = "tfacc-hook-password"
}
`, target, events)
}

// testAccCheckWebhookGone passes when the webhook with the given id
// ("<project>/<webhook>") is not in the project's webhook list.
func testAccCheckWebhookGone(id *string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		projectID, webhookID, err := splitNumericImportID(*id)
		if err != nil {
			return err
		}
		c, err := testAccClient()
		if err != nil {
			return err
		}
		w, err := getWebhook(context.Background(), c, projectID, webhookID)
		if err != nil {
			return err
		}
		if w != nil {
			return fmt.Errorf("webhook %s still exists", *id)
		}
		return nil
	}
}

func TestAccProjectWebhookResource(t *testing.T) {
	const name = "vikunja_project_webhook.test"
	var id, webhookID string
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckProjectDestroyed,
		Steps: []resource.TestStep{
			{
				Config: testAccWebhookConfig(`"task.created"`, "https://example.com/hook"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet(name, "id"),
					resource.TestCheckResourceAttrPair(name, "project_id", "vikunja_project.test", "id"),
					resource.TestCheckResourceAttr(name, "target_url", "https://example.com/hook"),
					resource.TestCheckResourceAttr(name, "events.#", "1"),
					resource.TestCheckTypeSetElemAttr(name, "events.*", "task.created"),
					resource.TestCheckResourceAttr(name, "secret", "tfacc-signing-secret"),
					testAccCapture(&id, name, "id"),
					testAccCapture(&webhookID, name, "webhook_id"),
				),
			},
			{
				// The events change in place: same webhook.
				Config: testAccWebhookConfig(`"task.created", "task.updated"`, "https://example.com/hook"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(name, "events.#", "2"),
					resource.TestCheckTypeSetElemAttr(name, "events.*", "task.updated"),
					resource.TestCheckResourceAttrPtr(name, "webhook_id", &webhookID),
					resource.TestCheckResourceAttr(name, "secret", "tfacc-signing-secret"),
				),
			},
			{
				// The second plan shows no diff, although the API never returns the secrets.
				Config:   testAccWebhookConfig(`"task.created", "task.updated"`, "https://example.com/hook"),
				PlanOnly: true,
			},
			{
				// The API never returns the secrets, so they cannot come back through an import.
				ResourceName:            name,
				ImportState:             true,
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"secret", "basic_auth_user", "basic_auth_password"},
			},
			{
				// Another target URL cannot be changed in place: a new webhook.
				Config: testAccWebhookConfig(`"task.created", "task.updated"`, "https://example.com/other"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(name, "target_url", "https://example.com/other"),
					testAccAttrDiffers(name, "webhook_id", &webhookID),
					testAccCapture(&id, name, "id"),
				),
			},
			{
				// Removing it from the configuration deletes it while the project is still there.
				Config: testAccWebhookProject,
				Check:  testAccCheckWebhookGone(&id),
			},
		},
	})
}

func TestAccProjectWebhookResourceServerValidation(t *testing.T) {
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckProjectDestroyed,
		Steps: []resource.TestStep{
			{
				// The schema cannot know the event names; the server rejects this one.
				Config: testAccWebhookProject + `
resource "vikunja_project_webhook" "test" {
  project_id = vikunja_project.test.id
  target_url = "https://example.com/hook"
  events     = ["no.such.event"]
}
`,
				ExpectError: regexp.MustCompile(`Creating webhook failed[\s\S]*HTTP 4\d\d`),
			},
		},
	})
}

func TestAccProjectWebhookResourceConfigValidation(t *testing.T) {
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: `
resource "vikunja_project_webhook" "test" {
  project_id      = 1
  target_url      = "https://example.com/hook"
  events          = ["task.created"]
  basic_auth_user = "only-a-user"
}
`,
				ExpectError: regexp.MustCompile(`basic_auth_password`),
			},
		},
	})
}

func TestAccProjectWebhookResourceImportRejectsBadID(t *testing.T) {
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:        testAccWebhookConfig(`"task.created"`, "https://example.com/hook"),
				ResourceName:  "vikunja_project_webhook.test",
				ImportState:   true,
				ImportStateId: "not-an-id",
				ExpectError:   regexp.MustCompile(`Invalid import id`),
			},
		},
	})
}
