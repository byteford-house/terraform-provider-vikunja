package provider

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

const testAccShareProject = `
resource "vikunja_project" "test" {
  title = "tfacc share"
}
`

// testAccCheckShareGone passes when the link share with the given id
// ("<project>/<share>") does not exist. With the project still alive Vikunja
// answers 404 for a deleted share.
func testAccCheckShareGone(id *string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		projectID, shareID, err := splitNumericImportID(*id)
		if err != nil {
			return err
		}
		c, err := testAccClient()
		if err != nil {
			return err
		}
		resp, err := c.GetLinkShareWithResponse(context.Background(), int(projectID), int(shareID))
		if err != nil {
			return err
		}
		if resp.StatusCode() != http.StatusNotFound {
			return fmt.Errorf("share %s: expected HTTP 404, got %s", *id, describeStatus(resp.StatusCode(), resp.Body))
		}
		return nil
	}
}

func TestAccProjectShareResource(t *testing.T) {
	const name = "vikunja_project_share.test"
	var id, shareID string
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckProjectDestroyed,
		Steps: []resource.TestStep{
			{
				Config: testAccShareProject + `
resource "vikunja_project_share" "test" {
  project_id = vikunja_project.test.id
  name       = "tfacc guests"
  permission = 1
  password   = "tfacc-share-password"
}
`,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet(name, "id"),
					resource.TestCheckResourceAttrPair(name, "project_id", "vikunja_project.test", "id"),
					resource.TestCheckResourceAttrSet(name, "share_id"),
					resource.TestCheckResourceAttr(name, "name", "tfacc guests"),
					resource.TestCheckResourceAttr(name, "permission", "1"),
					resource.TestCheckResourceAttr(name, "sharing_type", "2"),
					resource.TestCheckResourceAttrSet(name, "hash"),
					resource.TestCheckResourceAttr(name, "password", "tfacc-share-password"),
					testAccCapture(&id, name, "id"),
					testAccCapture(&shareID, name, "share_id"),
				),
			},
			{
				// The second plan shows no diff, although the API never returns the password.
				Config: testAccShareProject + `
resource "vikunja_project_share" "test" {
  project_id = vikunja_project.test.id
  name       = "tfacc guests"
  permission = 1
  password   = "tfacc-share-password"
}
`,
				PlanOnly: true,
			},
			{
				ResourceName:            name,
				ImportState:             true,
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"password"},
			},
			{
				// A link share cannot be changed: the new settings make a new share.
				Config: testAccShareProject + `
resource "vikunja_project_share" "test" {
  project_id = vikunja_project.test.id
  permission = 2
}
`,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(name, "permission", "2"),
					resource.TestCheckResourceAttr(name, "name", ""),
					resource.TestCheckResourceAttr(name, "sharing_type", "1"),
					resource.TestCheckNoResourceAttr(name, "password"),
					testAccAttrDiffers(name, "share_id", &shareID),
					testAccCheckShareGone(&id), // the old one was deleted
					testAccCapture(&id, name, "id"),
				),
			},
			{
				// Removing it from the configuration deletes it while the project is still there.
				Config: testAccShareProject,
				Check:  testAccCheckShareGone(&id),
			},
		},
	})
}

func TestAccProjectShareResourceInvalidPermission(t *testing.T) {
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: `
resource "vikunja_project_share" "test" {
  project_id = 1
  permission = 3
}
`,
				ExpectError: regexp.MustCompile(`permission`),
			},
		},
	})
}

func TestAccProjectShareResourceImportRejectsBadID(t *testing.T) {
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:        `resource "vikunja_project_share" "x" { project_id = 1 }`,
				ResourceName:  "vikunja_project_share.x",
				ImportState:   true,
				ImportStateId: "1/not-a-number",
				ExpectError:   regexp.MustCompile(`Invalid import id`),
			},
		},
	})
}

// The combined configuration of the card: a team of two users, one of them a
// team admin, and a link share of a project, applied, planned again without a
// diff, and destroyed.
func TestAccTeamWithMembersAndShare(t *testing.T) {
	alice, bob := testAccRegisterUser(t), testAccRegisterUser(t)
	config := fmt.Sprintf(`
resource "vikunja_project" "test" {
  title = "tfacc team and share"
}

resource "vikunja_project_share" "test" {
  project_id = vikunja_project.test.id
  name       = "tfacc read only"
}

resource "vikunja_project_webhook" "test" {
  project_id = vikunja_project.test.id
  target_url = "https://example.com/hook"
  events     = ["task.created"]
}

resource "vikunja_team" "test" {
  name = "tfacc two users"
}

resource "vikunja_team_member" "alice" {
  team_id  = vikunja_team.test.id
  username = %q
  admin    = true
}

resource "vikunja_team_member" "bob" {
  team_id  = vikunja_team.test.id
  username = %q
}
`, alice, bob)
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy: resource.ComposeAggregateTestCheckFunc(
			testAccCheckProjectDestroyed,
			testAccCheckTeamDestroyed,
		),
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("vikunja_team_member.alice", "admin", "true"),
					resource.TestCheckResourceAttr("vikunja_team_member.bob", "admin", "false"),
					resource.TestCheckResourceAttr("vikunja_project_share.test", "sharing_type", "1"),
				),
			},
			{
				Config:   config,
				PlanOnly: true,
			},
		},
	})
}
