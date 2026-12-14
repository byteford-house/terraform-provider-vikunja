package provider

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/byteford-house/terraform-provider-vikunja/internal/client"
)

// The provider logs in with an API token and nothing else. The test makes a
// user and two tokens for it (the write set and the read-only set of
// token_permissions_test.go), then runs a project, a project view, a kanban
// bucket and a label through create, read, update, import and destroy with the
// write token, and a plan with the read-only one.

const testAccTokenExpiry = "2098-01-02T03:04:05Z"

// testAccCheckRouteKeys fails the test unless GET /routes of the container
// has every (group, permission) of the set, behind the route the set names.
func testAccCheckRouteKeys(t *testing.T, set []routePermission) {
	t.Helper()
	routes := testAccRoutes(t)
	bad := false
	for _, want := range set {
		got, ok := routes[want.Group][want.Permission]
		switch {
		case !ok:
			t.Errorf("GET /routes has no %s.%s (wanted %s %s)", want.Group, want.Permission, want.Method, want.Path)
			bad = true
		case got.Method != want.Method || got.Path != want.Path:
			t.Errorf("GET /routes: %s.%s is %s %s, wanted %s %s", want.Group, want.Permission, got.Method, got.Path, want.Method, want.Path)
			bad = true
		}
	}
	if bad {
		t.FailNow()
	}
}

// testAccCreateToken makes an API token for the user behind uc with exactly
// the permissions of the set, through PUT /tokens.
func testAccCreateToken(t *testing.T, uc *client.ClientWithResponses, title string, set []routePermission) string {
	t.Helper()
	perms := client.ModelsAPIPermissions(permissionMap(set))
	expires := testAccTokenExpiry
	out, err := uc.CreateAPITokenWithResponse(context.Background(), client.ModelsAPIToken{Title: &title, Permissions: &perms, ExpiresAt: &expires})
	if err != nil {
		t.Fatalf("creating token %q: %s", title, scrub(err.Error()))
	}
	if out.StatusCode() != http.StatusCreated || out.JSON201 == nil || deref(out.JSON201.Token) == "" {
		t.Fatalf("creating token %q: %s", title, describeStatus(out.StatusCode(), out.Body))
	}
	return *out.JSON201.Token
}

// testAccTokenClient is a client that sends the token as the Bearer token.
func testAccTokenClient(token string) (*client.ClientWithResponses, error) {
	base, err := apiURL(os.Getenv(envEndpoint))
	if err != nil {
		return nil, err
	}
	return newAPIClient(&http.Client{Timeout: requestTimeout}, base, token)
}

// testAccBoardResourceExists looks one project, view, bucket or label of the
// state up with the client. ok is false for any other resource type.
func testAccBoardResourceExists(ctx context.Context, c *client.ClientWithResponses, rs *terraform.ResourceState) (exists, ok bool, err error) {
	// The numeric ids of the resource; the "id" of a view or a bucket is a
	// path and is not one of them.
	num := func(attr string) int64 {
		v, perr := strconv.ParseInt(rs.Primary.Attributes[attr], 10, 64)
		if perr != nil && err == nil {
			err = fmt.Errorf("%s is not a number: %v", attr, perr)
		}
		return v
	}
	switch rs.Type {
	case "vikunja_project":
		id := num("id")
		if err != nil {
			return false, true, err
		}
		p, gerr := getProject(ctx, c, id)
		return p != nil, true, gerr
	case "vikunja_label":
		id := num("id")
		if err != nil {
			return false, true, err
		}
		l, gerr := getLabel(ctx, c, id)
		return l != nil, true, gerr
	case "vikunja_project_view":
		project, view := num("project_id"), num("view_id")
		if err != nil {
			return false, true, err
		}
		v, gerr := getProjectView(ctx, c, project, view)
		return v != nil, true, gerr
	case "vikunja_kanban_bucket":
		project, view, bucket := num("project_id"), num("view_id"), num("bucket_id")
		if err != nil {
			return false, true, err
		}
		b, gerr := getBucket(ctx, c, project, view, bucket)
		return b != nil, true, gerr
	}
	return false, false, nil
}

// testAccCheckBoard looks every project, view, bucket and label of the state
// up with the token, and passes when they all exist (want) or are all gone.
// Reading with the same token also shows that it can read.
func testAccCheckBoard(token *string, want bool) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		c, err := testAccTokenClient(*token)
		if err != nil {
			return err
		}
		n := 0
		for name, rs := range s.RootModule().Resources {
			exists, ok, err := testAccBoardResourceExists(context.Background(), c, rs)
			if err != nil {
				return fmt.Errorf("%s: %v", name, err)
			}
			if !ok {
				continue
			}
			if exists != want {
				return fmt.Errorf("%s: exists = %v, want %v", name, exists, want)
			}
			n++
		}
		if n != 4 {
			return fmt.Errorf("checked %d resources, want 4", n)
		}
		return nil
	}
}

// testAccExpectUnauthorized sends a write that the read-only token must not
// be able to make, and fails the test unless Vikunja answers 401.
func testAccExpectUnauthorized(t *testing.T, token string) {
	t.Helper()
	base, err := apiURL(os.Getenv(envEndpoint))
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest(http.MethodPut, base+"/labels", bytes.NewReader([]byte(`{"title": "not allowed"}`)))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := (&http.Client{Timeout: requestTimeout}).Do(req)
	if err != nil {
		t.Fatalf("PUT /labels: %s", scrub(err.Error(), token))
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("PUT /labels with the read-only token: HTTP %d, want 401", resp.StatusCode)
	}
}

func testAccAPITokenConfig(token, suffix string) string {
	return fmt.Sprintf(`
provider "vikunja" {
  api_token = %q
}

resource "vikunja_project" "board" {
  title = "tfacc token project%[2]s"
}

resource "vikunja_project_view" "kanban" {
  project_id = vikunja_project.board.id
  title      = "Board%[2]s"
  view_kind  = "kanban"
}

resource "vikunja_kanban_bucket" "review" {
  project_id = vikunja_project.board.id
  view_id    = vikunja_project_view.kanban.view_id
  title      = "Review%[2]s"
  limit      = 3
}

resource "vikunja_label" "bug" {
  title     = "tfacc token label%[2]s"
  hex_color = "ff0000"
}
`, token, suffix)
}

func TestAccProviderAPIToken(t *testing.T) {
	// A user of its own, so that its tokens see only what this test makes.
	username, password := testAccRegisterUserWithPassword(t)
	testAccCheckRouteKeys(t, tokenWriteRoutes)

	admin, err := testAccClient()
	if err != nil {
		t.Fatal(err)
	}
	uc, err := loginAs(context.Background(), admin, username, password)
	if err != nil {
		t.Fatal(err)
	}
	writeToken := testAccCreateToken(t, uc, "tfacc write", tokenWriteRoutes)
	readToken := testAccCreateToken(t, uc, "tfacc read", tokenReadRoutes)

	// The provider is configured with api_token only (the endpoint comes from
	// the environment): the login of the other tests must not be set, or the
	// provider refuses the mix.
	for _, name := range []string{envUsername, envPassword, envAPIToken} {
		t.Setenv(name, "")
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckBoard(&writeToken, false),
		Steps: []resource.TestStep{
			{
				Config: testAccAPITokenConfig(writeToken, ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet("vikunja_project.board", "id"),
					resource.TestCheckResourceAttrSet("vikunja_project_view.kanban", "view_id"),
					resource.TestCheckResourceAttrSet("vikunja_kanban_bucket.review", "bucket_id"),
					resource.TestCheckResourceAttrSet("vikunja_label.bug", "id"),
					resource.TestCheckResourceAttr("vikunja_kanban_bucket.review", "limit", "3"),
					resource.TestCheckResourceAttr("vikunja_label.bug", "hex_color", "ff0000"),
					testAccCheckBoard(&writeToken, true),
				),
			},
			{
				// The second plan shows no diff: reading works with the token.
				Config:   testAccAPITokenConfig(writeToken, ""),
				PlanOnly: true,
			},
			{
				// Update in place.
				Config: testAccAPITokenConfig(writeToken, " renamed"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("vikunja_project.board", "title", "tfacc token project renamed"),
					resource.TestCheckResourceAttr("vikunja_project_view.kanban", "title", "Board renamed"),
					resource.TestCheckResourceAttr("vikunja_kanban_bucket.review", "title", "Review renamed"),
					resource.TestCheckResourceAttr("vikunja_label.bug", "title", "tfacc token label renamed"),
					testAccCheckBoard(&writeToken, true),
				),
			},
			{ResourceName: "vikunja_project.board", ImportState: true, ImportStateVerify: true},
			{ResourceName: "vikunja_project_view.kanban", ImportState: true, ImportStateVerify: true},
			{ResourceName: "vikunja_kanban_bucket.review", ImportState: true, ImportStateVerify: true},
			{ResourceName: "vikunja_label.bug", ImportState: true, ImportStateVerify: true},
			{
				// The read-only token refreshes and plans all four without a
				// diff, and cannot write.
				PreConfig: func() { testAccExpectUnauthorized(t, readToken) },
				Config:    testAccAPITokenConfig(readToken, " renamed"),
				PlanOnly:  true,
			},
			{
				// Back to the write token, which the destroy needs.
				Config:   testAccAPITokenConfig(writeToken, " renamed"),
				PlanOnly: true,
			},
		},
	})
}
