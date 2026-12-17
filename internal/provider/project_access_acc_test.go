package provider

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/byteford-house/terraform-provider-vikunja/internal/client"
)

// Acceptance tests of vikunja_project_user_share and
// vikunja_project_team_share. A second user ("bob") looks at the shared
// project with its own login: GET /projects/<id>, the status code only. It
// answers 403 or 404 before the share exists and after it is gone, and 200
// while it exists.

const testAccShareProjectConfig = `
resource "vikunja_project" "test" {
  title = "tfacc user and team share"
}
`

// testAccUserClient logs in as a registered user.
func testAccUserClient(t *testing.T, name, password string) *client.ClientWithResponses {
	t.Helper()
	admin, err := testAccClient()
	if err != nil {
		t.Fatal(err)
	}
	uc, err := loginAs(context.Background(), admin, name, password)
	if err != nil {
		t.Fatal(err)
	}
	return uc
}

// testAccProjectStatus is the status code of GET /projects/<id> for the
// client's user, nothing else of the answer.
func testAccProjectStatus(uc *client.ClientWithResponses, projectID int64) (int, error) {
	resp, err := uc.GetProjectWithResponse(context.Background(), int(projectID))
	if err != nil {
		return 0, err
	}
	return resp.StatusCode(), nil
}

// testAccProjectID returns the numeric id of a vikunja_project in the state.
func testAccProjectID(s *terraform.State, name string) (int64, error) {
	rs, ok := s.RootModule().Resources[name]
	if !ok {
		return 0, fmt.Errorf("%s is not in the state", name)
	}
	return strconv.ParseInt(rs.Primary.ID, 10, 64)
}

// testAccCheckCanRead passes when the user's GET /projects/<id> for the
// project in the state answers 200 (want) or 403/404 (not want).
func testAccCheckCanRead(uc *client.ClientWithResponses, projectName string, want bool) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		id, err := testAccProjectID(s, projectName)
		if err != nil {
			return err
		}
		status, err := testAccProjectStatus(uc, id)
		if err != nil {
			return err
		}
		switch {
		case want && status != http.StatusOK:
			return fmt.Errorf("GET /projects/%d as the second user: HTTP %d, want 200", id, status)
		case !want && status != http.StatusForbidden && status != http.StatusNotFound:
			return fmt.Errorf("GET /projects/%d as the second user: HTTP %d, want 403 or 404", id, status)
		}
		return nil
	}
}

// testAccExpectUserPermission passes when the list of the project's users
// (read with the admin's login, not through the resource) has the user with
// the permission, or, for -1, does not have the user.
func testAccExpectUserPermission(projectName, username string, want int) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		id, err := testAccProjectID(s, projectName)
		if err != nil {
			return err
		}
		c, err := testAccClient()
		if err != nil {
			return err
		}
		got := -1
		u, err := findProjectUser(context.Background(), c, id, username)
		if err != nil {
			return err
		}
		if u != nil {
			got = int(permissionOf(u.Permission, 0))
		}
		if got != want {
			return fmt.Errorf("Vikunja lists the permission %d for user %q on project %d, want %d", got, username, id, want)
		}
		return nil
	}
}

// testAccExpectTeamPermission is the same for the team with the id captured
// in teamID.
func testAccExpectTeamPermission(projectName string, teamID *string, want int) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		project, err := testAccProjectID(s, projectName)
		if err != nil {
			return err
		}
		team, err := strconv.ParseInt(*teamID, 10, 64)
		if err != nil {
			return err
		}
		c, err := testAccClient()
		if err != nil {
			return err
		}
		got := -1
		t, err := findProjectTeam(context.Background(), c, project, team)
		if err != nil {
			return err
		}
		if t != nil {
			got = int(permissionOf(t.Permission, 0))
		}
		if got != want {
			return fmt.Errorf("Vikunja lists the permission %d for team %d on project %d, want %d", got, team, project, want)
		}
		return nil
	}
}

// testAccSameAttr passes when the attribute still has the value captured
// earlier: the resource was changed in place, not replaced.
func testAccSameAttr(name, attr string, prev *string) resource.TestCheckFunc {
	return resource.TestCheckResourceAttrWith(name, attr, func(v string) error {
		if v == "" || v != *prev {
			return fmt.Errorf("%s.%s is %q, expected the unchanged %q", name, attr, v, *prev)
		}
		return nil
	})
}

func TestAccProjectUserShare(t *testing.T) {
	bob, bobPassword := testAccRegisterUserWithPassword(t)
	bc := testAccUserClient(t, bob, bobPassword)
	const name = "vikunja_project_user_share.test"
	config := func(permission string) string {
		return testAccShareProjectConfig + fmt.Sprintf(`
resource "vikunja_project_user_share" "test" {
  project_id = vikunja_project.test.id
  username   = %q
%s}
`, bob, permission)
	}
	var id string
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckProjectDestroyed,
		Steps: []resource.TestStep{
			{
				// Before: the second user cannot read the project.
				Config: testAccShareProjectConfig,
				Check:  testAccCheckCanRead(bc, "vikunja_project.test", false),
			},
			{
				// Create with the default permission, read only.
				Config: config(""),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrPair(name, "project_id", "vikunja_project.test", "id"),
					resource.TestCheckResourceAttr(name, "username", bob),
					resource.TestCheckResourceAttr(name, "permission", "0"),
					resource.TestCheckResourceAttrSet(name, "id"),
					testAccCapture(&id, name, "id"),
					testAccCheckCanRead(bc, "vikunja_project.test", true),
					testAccExpectUserPermission("vikunja_project.test", bob, 0),
				),
			},
			{
				// The second plan shows no diff.
				Config:   config(""),
				PlanOnly: true,
			},
			{
				// The permission changes in place: the id stays.
				Config: config("  permission = 1\n"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(name, "permission", "1"),
					testAccSameAttr(name, "id", &id),
					testAccCheckCanRead(bc, "vikunja_project.test", true),
					testAccExpectUserPermission("vikunja_project.test", bob, 1),
				),
			},
			{
				ResourceName:      name,
				ImportState:       true,
				ImportStateVerify: true,
			},
			{
				// Removing the share from the configuration deletes it, and the
				// second user cannot read the project again.
				Config: testAccShareProjectConfig,
				Check: resource.ComposeAggregateTestCheckFunc(
					testAccCheckCanRead(bc, "vikunja_project.test", false),
					testAccExpectUserPermission("vikunja_project.test", bob, -1),
				),
			},
		},
	})
}

// Sharing with the owner of the project fails with Vikunja's message, which
// carries no secret.
func TestAccProjectUserShareWithOwnerFails(t *testing.T) {
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckProjectDestroyed,
		Steps: []resource.TestStep{
			{
				Config: testAccShareProjectConfig + fmt.Sprintf(`
resource "vikunja_project_user_share" "owner" {
  project_id = vikunja_project.test.id
  username   = %q
}
`, os.Getenv(envUsername)),
				// Terraform wraps long lines: allow white space and the box
				// drawing of the error frame between the words.
				ExpectError: regexp.MustCompile(`409:?[\s│]+This[\s│]+user[\s│]+already[\s│]+has[\s│]+access[\s│]+to[\s│]+this[\s│]+project`),
			},
		},
	})
}

func TestAccProjectTeamShare(t *testing.T) {
	bob, bobPassword := testAccRegisterUserWithPassword(t)
	bc := testAccUserClient(t, bob, bobPassword)
	const name = "vikunja_project_team_share.test"
	base := testAccShareProjectConfig + fmt.Sprintf(`
resource "vikunja_team" "test" {
  name = "tfacc project team"
}

resource "vikunja_team_member" "bob" {
  team_id  = vikunja_team.test.id
  username = %q
}
`, bob)
	config := func(permission string) string {
		return base + fmt.Sprintf(`
resource "vikunja_project_team_share" "test" {
  project_id = vikunja_project.test.id
  team_id    = vikunja_team.test.id
%s}
`, permission)
	}
	var id, teamID string
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy: resource.ComposeAggregateTestCheckFunc(
			testAccCheckProjectDestroyed,
			testAccCheckTeamDestroyed,
		),
		Steps: []resource.TestStep{
			{
				// Before: bob is in the team, and the team has no access.
				Config: base,
				Check: resource.ComposeAggregateTestCheckFunc(
					testAccCapture(&teamID, "vikunja_team.test", "id"),
					testAccCheckCanRead(bc, "vikunja_project.test", false),
				),
			},
			{
				Config: config(""),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrPair(name, "project_id", "vikunja_project.test", "id"),
					resource.TestCheckResourceAttrPair(name, "team_id", "vikunja_team.test", "id"),
					resource.TestCheckResourceAttr(name, "permission", "0"),
					resource.TestCheckResourceAttrSet(name, "id"),
					testAccCapture(&id, name, "id"),
					testAccCheckCanRead(bc, "vikunja_project.test", true),
					testAccExpectTeamPermission("vikunja_project.test", &teamID, 0),
				),
			},
			{
				Config:   config(""),
				PlanOnly: true,
			},
			{
				Config: config("  permission = 2\n"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(name, "permission", "2"),
					testAccSameAttr(name, "id", &id),
					testAccCheckCanRead(bc, "vikunja_project.test", true),
					testAccExpectTeamPermission("vikunja_project.test", &teamID, 2),
				),
			},
			{
				ResourceName:      name,
				ImportState:       true,
				ImportStateVerify: true,
			},
			{
				// The share goes; the team and its member stay.
				Config: base,
				Check: resource.ComposeAggregateTestCheckFunc(
					testAccCheckCanRead(bc, "vikunja_project.test", false),
					testAccExpectTeamPermission("vikunja_project.test", &teamID, -1),
				),
			},
		},
	})
}

func TestAccProjectShareInvalidPermission(t *testing.T) {
	for name, config := range map[string]string{
		"user": `
resource "vikunja_project_user_share" "test" {
  project_id = 1
  username   = "someone"
  permission = 3
}
`,
		"team": `
resource "vikunja_project_team_share" "test" {
  project_id = 1
  team_id    = 1
  permission = -1
}
`,
	} {
		t.Run(name, func(t *testing.T) {
			resource.Test(t, resource.TestCase{
				PreCheck:                 func() { testAccPreCheck(t) },
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				Steps:                    []resource.TestStep{{Config: config, ExpectError: regexp.MustCompile(`permission`)}},
			})
		})
	}
}

func TestAccProjectShareImportRejectsBadID(t *testing.T) {
	const userConfig = `resource "vikunja_project_user_share" "x" {
  project_id = 1
  username   = "someone"
}`
	const teamConfig = `resource "vikunja_project_team_share" "x" {
  project_id = 1
  team_id    = 1
}`
	for _, tc := range []struct{ resource, config, id string }{
		{"vikunja_project_user_share", userConfig, "alice"},
		{"vikunja_project_user_share", userConfig, "x/alice"},
		{"vikunja_project_team_share", teamConfig, "1/alice"},
		{"vikunja_project_team_share", teamConfig, "1"},
	} {
		t.Run(tc.resource+" "+tc.id, func(t *testing.T) {
			resource.Test(t, resource.TestCase{
				PreCheck:                 func() { testAccPreCheck(t) },
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				Steps: []resource.TestStep{{
					Config:        tc.config,
					ResourceName:  tc.resource + ".x",
					ImportState:   true,
					ImportStateId: tc.id,
					ExpectError:   regexp.MustCompile(`Invalid import id`),
				}},
			})
		})
	}
}

// The provider logs in with an API token whose permissions are exactly the
// share sets of project_access_test.go. The test makes the owner, a project
// and a team with the owner's login, then creates, reads, updates and imports
// both shares with the token, plans with the read-only token, and destroys
// with the write token.
func TestAccProjectShareAPIToken(t *testing.T) {
	owner, ownerPassword := testAccRegisterUserWithPassword(t)
	bob, bobPassword := testAccRegisterUserWithPassword(t)
	testAccCheckRouteKeys(t, shareWriteRoutes)

	oc := testAccUserClient(t, owner, ownerPassword)
	bc := testAccUserClient(t, bob, bobPassword)
	ctx := context.Background()
	title := "tfacc share token project"
	p, err := oc.CreateProjectWithResponse(ctx, client.ModelsProject{Title: &title})
	if err != nil {
		t.Fatalf("creating the project: %s", scrub(err.Error()))
	}
	if p.JSON201 == nil || p.JSON201.Id == nil {
		t.Fatalf("creating the project: %s", describeStatus(p.StatusCode(), p.Body))
	}
	projectID := int64(*p.JSON201.Id)
	teamName := "tfacc share token team"
	tm, err := oc.CreateTeamWithResponse(ctx, client.ModelsTeam{Name: &teamName})
	if err != nil {
		t.Fatalf("creating the team: %s", scrub(err.Error()))
	}
	if tm.JSON201 == nil || tm.JSON201.Id == nil {
		t.Fatalf("creating the team: %s", describeStatus(tm.StatusCode(), tm.Body))
	}
	teamID := int64(*tm.JSON201.Id)
	t.Cleanup(func() {
		_, _ = oc.DeleteProjectWithResponse(ctx, int(projectID))
		_, _ = oc.DeleteTeamWithResponse(ctx, int(teamID))
	})

	writeToken := testAccCreateToken(t, oc, "tfacc share write", shareWriteRoutes)
	readToken := testAccCreateToken(t, oc, "tfacc share read", shareReadRoutes)
	// The provider uses the token alone: the login of the other tests must not
	// be set, or the provider refuses the mix.
	for _, name := range []string{envUsername, envPassword, envAPIToken} {
		t.Setenv(name, "")
	}

	config := func(token string, userPermission, teamPermission int) string {
		return fmt.Sprintf(`
provider "vikunja" {
  api_token = %q
}

resource "vikunja_project_user_share" "bob" {
  project_id = %d
  username   = %q
  permission = %d
}

resource "vikunja_project_team_share" "ops" {
  project_id = %d
  team_id    = %d
  permission = %d
}
`, token, projectID, bob, userPermission, projectID, teamID, teamPermission)
	}
	canRead := func(want bool) error {
		status, err := testAccProjectStatus(bc, projectID)
		if err != nil {
			return err
		}
		if want != (status == http.StatusOK) {
			return fmt.Errorf("GET /projects/%d as the second user: HTTP %d, readable wanted: %v", projectID, status, want)
		}
		return nil
	}
	// Before the apply bob cannot read the project; after the destroy neither
	// share is left and bob cannot read it again.
	if err := canRead(false); err != nil {
		t.Fatal(err)
	}
	destroyed := func(*terraform.State) error {
		if err := canRead(false); err != nil {
			return err
		}
		if u, err := findProjectUser(ctx, oc, projectID, bob); err != nil || u != nil {
			return fmt.Errorf("the user share is still listed (error: %v)", err)
		}
		if tt, err := findProjectTeam(ctx, oc, projectID, teamID); err != nil || tt != nil {
			return fmt.Errorf("the team share is still listed (error: %v)", err)
		}
		return nil
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             destroyed,
		Steps: []resource.TestStep{
			{
				Config: config(writeToken, 0, 0),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("vikunja_project_user_share.bob", "permission", "0"),
					resource.TestCheckResourceAttr("vikunja_project_team_share.ops", "permission", "0"),
					func(*terraform.State) error { return canRead(true) },
				),
			},
			{
				// The read-only token plans without a diff: refresh works.
				Config:   config(readToken, 0, 0),
				PlanOnly: true,
			},
			{
				// ... and cannot change anything: Vikunja answers 401.
				Config:      config(readToken, 1, 1),
				ExpectError: regexp.MustCompile(`401`),
			},
			{
				// The write token updates both in place.
				Config: config(writeToken, 1, 2),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("vikunja_project_user_share.bob", "permission", "1"),
					resource.TestCheckResourceAttr("vikunja_project_team_share.ops", "permission", "2"),
					func(*terraform.State) error { return canRead(true) },
				),
			},
			{ResourceName: "vikunja_project_user_share.bob", ImportState: true, ImportStateVerify: true},
			{ResourceName: "vikunja_project_team_share.ops", ImportState: true, ImportStateVerify: true},
		},
	})
}
