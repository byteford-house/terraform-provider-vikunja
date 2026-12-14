package provider

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// testAccCheckTeamDestroyed passes when every vikunja_team in the state is gone.
func testAccCheckTeamDestroyed(s *terraform.State) error {
	c, err := testAccClient()
	if err != nil {
		return err
	}
	for _, rs := range s.RootModule().Resources {
		if rs.Type != "vikunja_team" {
			continue
		}
		id, err := strconv.ParseInt(rs.Primary.ID, 10, 64)
		if err != nil {
			return err
		}
		t, err := getTeam(context.Background(), c, id)
		if err != nil {
			return err
		}
		if t != nil {
			return fmt.Errorf("team %d still exists", id)
		}
	}
	return nil
}

// testAccCheckTeamGone passes when the team with the given id is gone.
func testAccCheckTeamGone(id *string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		n, err := strconv.ParseInt(*id, 10, 64)
		if err != nil {
			return err
		}
		c, err := testAccClient()
		if err != nil {
			return err
		}
		t, err := getTeam(context.Background(), c, n)
		if err != nil {
			return err
		}
		if t != nil {
			return fmt.Errorf("team %d still exists", n)
		}
		return nil
	}
}

const testAccKeepProject = `
resource "vikunja_project" "keep" {
  title = "tfacc keep"
}
`

func TestAccTeamResource(t *testing.T) {
	const name = "vikunja_team.test"
	var id string
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckTeamDestroyed,
		Steps: []resource.TestStep{
			{
				Config: `
resource "vikunja_team" "test" {
  name = "tfacc team"
}
`,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet(name, "id"),
					resource.TestCheckResourceAttr(name, "name", "tfacc team"),
					resource.TestCheckResourceAttr(name, "description", ""),
					resource.TestCheckResourceAttr(name, "is_public", "false"),
					testAccCapture(&id, name, "id"),
				),
			},
			{
				Config: `
resource "vikunja_team" "test" {
  name        = "tfacc team renamed"
  description = "updated"
  is_public   = true
}
`,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(name, "name", "tfacc team renamed"),
					resource.TestCheckResourceAttr(name, "description", "updated"),
					resource.TestCheckResourceAttr(name, "is_public", "true"),
					resource.TestCheckResourceAttrPtr(name, "id", &id), // updated in place
				),
			},
			{
				// The second plan shows no diff.
				Config: `
resource "vikunja_team" "test" {
  name        = "tfacc team renamed"
  description = "updated"
  is_public   = true
}
`,
				PlanOnly: true,
			},
			{
				ResourceName:      name,
				ImportState:       true,
				ImportStateVerify: true,
			},
			{
				// Removing it from the configuration deletes the team.
				Config: testAccKeepProject,
				Check:  testAccCheckTeamGone(&id),
			},
		},
	})
}

func TestAccTeamResourceImportRejectsBadID(t *testing.T) {
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:        `resource "vikunja_team" "test" { name = "tfacc team" }`,
				ResourceName:  "vikunja_team.test",
				ImportState:   true,
				ImportStateId: "not-a-number",
				ExpectError:   regexp.MustCompile(`Invalid import id`),
			},
		},
	})
}

const testAccTeamOnly = `
resource "vikunja_team" "test" {
  name = "tfacc members"
}
`

func testAccTeamMembersConfig(alice, bob string, aliceAdmin, bobAdmin bool) string {
	return testAccTeamOnly + fmt.Sprintf(`
resource "vikunja_team_member" "alice" {
  team_id  = vikunja_team.test.id
  username = %q
  admin    = %t
}

resource "vikunja_team_member" "bob" {
  team_id  = vikunja_team.test.id
  username = %q
  admin    = %t
}
`, alice, aliceAdmin, bob, bobAdmin)
}

// testAccCheckMember passes when the user is in the team (want = true, with
// the given admin flag) or not in it (want = false).
func testAccCheckMember(teamID *string, username string, want, admin bool) resource.TestCheckFunc {
	return func(*terraform.State) error {
		n, err := strconv.ParseInt(*teamID, 10, 64)
		if err != nil {
			return err
		}
		c, err := testAccClient()
		if err != nil {
			return err
		}
		m, err := getTeamMember(context.Background(), c, n, username)
		if err != nil {
			return err
		}
		switch {
		case !want && m != nil:
			return fmt.Errorf("%s is still in team %d", username, n)
		case want && m == nil:
			return fmt.Errorf("%s is not in team %d", username, n)
		case want && (m.Admin != nil && *m.Admin) != admin:
			return fmt.Errorf("%s admin flag in the API is not %v", username, admin)
		}
		return nil
	}
}

func TestAccTeamMemberResource(t *testing.T) {
	alice, bob := testAccRegisterUser(t), testAccRegisterUser(t)
	const aliceRes, bobRes = "vikunja_team_member.alice", "vikunja_team_member.bob"
	var teamID string
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckTeamDestroyed,
		Steps: []resource.TestStep{
			{
				// A team of two users, alice is a team admin.
				Config: testAccTeamMembersConfig(alice, bob, true, false),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrPair(aliceRes, "team_id", "vikunja_team.test", "id"),
					resource.TestCheckResourceAttr(aliceRes, "username", alice),
					resource.TestCheckResourceAttr(aliceRes, "admin", "true"),
					resource.TestCheckResourceAttrSet(aliceRes, "user_id"),
					resource.TestCheckResourceAttr(bobRes, "admin", "false"),
					resource.TestCheckResourceAttrSet(bobRes, "user_id"),
					testAccCapture(&teamID, "vikunja_team.test", "id"),
					testAccCheckMember(&teamID, alice, true, true),
					testAccCheckMember(&teamID, bob, true, false),
				),
			},
			{
				// The admin flag changes in place, in both directions.
				Config: testAccTeamMembersConfig(alice, bob, false, true),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(aliceRes, "admin", "false"),
					resource.TestCheckResourceAttr(bobRes, "admin", "true"),
					testAccCheckMember(&teamID, alice, true, false),
					testAccCheckMember(&teamID, bob, true, true),
				),
			},
			{
				// The second plan shows no diff.
				Config:   testAccTeamMembersConfig(alice, bob, false, true),
				PlanOnly: true,
			},
			{
				ResourceName:      aliceRes,
				ImportState:       true,
				ImportStateVerify: true,
			},
			{
				// Removing bob from the configuration removes him from the team only.
				Config: testAccTeamOnly + fmt.Sprintf(`
resource "vikunja_team_member" "alice" {
  team_id  = vikunja_team.test.id
  username = %q
}
`, alice),
				Check: resource.ComposeAggregateTestCheckFunc(
					testAccCheckMember(&teamID, bob, false, false),
					testAccCheckMember(&teamID, alice, true, false),
				),
			},
		},
	})
}

func TestAccTeamMemberResourceUnknownUser(t *testing.T) {
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckTeamDestroyed,
		Steps: []resource.TestStep{
			{
				Config: testAccTeamOnly + `
resource "vikunja_team_member" "ghost" {
  team_id  = vikunja_team.test.id
  username = "tfacc-no-such-user"
}
`,
				ExpectError: regexp.MustCompile(`Adding team member failed[\s\S]*HTTP 4\d\d`),
			},
		},
	})
}

func TestAccTeamMemberResourceImportRejectsBadID(t *testing.T) {
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: `
resource "vikunja_team_member" "x" {
  team_id  = 1
  username = "u"
}
`,
				ResourceName:  "vikunja_team_member.x",
				ImportState:   true,
				ImportStateId: "no-slash",
				ExpectError:   regexp.MustCompile(`Invalid import id`),
			},
		},
	})
}
