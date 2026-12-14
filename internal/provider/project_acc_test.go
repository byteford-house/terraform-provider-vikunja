package provider

import (
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
)

const testAccProjectConfig = `
resource "vikunja_project" "test" {
  title       = "tfacc project"
  description = "created by the acceptance test"
  identifier  = "TFACC"
}
`

const testAccProjectConfigUpdated = `
resource "vikunja_project" "parent" {
  title = "tfacc parent"
}

resource "vikunja_project" "test" {
  title             = "tfacc project renamed"
  description       = "updated"
  identifier        = "TFACC"
  hex_color         = "00ff00"
  parent_project_id = vikunja_project.parent.id
}
`

// The updated configuration without the parent link.
const testAccProjectConfigNoParent = `
resource "vikunja_project" "parent" {
  title = "tfacc parent"
}

resource "vikunja_project" "test" {
  title       = "tfacc project renamed"
  description = "updated"
  identifier  = "TFACC"
  hex_color   = "00ff00"
}
`

// A rejection by the server (the schema cannot know that this parent does not
// exist) reaches the user as a diagnostic that carries the HTTP status.
const testAccProjectConfigMissingParent = `
resource "vikunja_project" "test" {
  title             = "tfacc missing parent"
  parent_project_id = 999999
}
`

func TestAccProjectResourceServerValidation(t *testing.T) {
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:      testAccProjectConfigMissingParent,
				ExpectError: regexp.MustCompile(`Creating project failed[\s\S]*HTTP 4\d\d`),
			},
		},
	})
}

func TestAccProjectResource(t *testing.T) {
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckProjectDestroyed,
		Steps: []resource.TestStep{
			{
				Config: testAccProjectConfig,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet("vikunja_project.test", "id"),
					resource.TestCheckResourceAttr("vikunja_project.test", "title", "tfacc project"),
					resource.TestCheckResourceAttr("vikunja_project.test", "description", "created by the acceptance test"),
					resource.TestCheckResourceAttr("vikunja_project.test", "identifier", "TFACC"),
					resource.TestCheckResourceAttr("vikunja_project.test", "hex_color", ""),
					resource.TestCheckNoResourceAttr("vikunja_project.test", "parent_project_id"),
				),
			},
			{
				// Update in place: same id, new values, a parent.
				Config: testAccProjectConfigUpdated,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("vikunja_project.test", "title", "tfacc project renamed"),
					resource.TestCheckResourceAttr("vikunja_project.test", "description", "updated"),
					resource.TestCheckResourceAttr("vikunja_project.test", "hex_color", "00ff00"),
					resource.TestCheckResourceAttrPair("vikunja_project.test", "parent_project_id", "vikunja_project.parent", "id"),
				),
			},
			{
				// The second plan shows no diff.
				Config:   testAccProjectConfigUpdated,
				PlanOnly: true,
			},
			{
				// Removing parent_project_id moves the project back to the top level.
				Config: testAccProjectConfigNoParent,
				Check:  resource.TestCheckNoResourceAttr("vikunja_project.test", "parent_project_id"),
			},
			{
				Config:   testAccProjectConfigNoParent,
				PlanOnly: true,
			},
			{
				ResourceName:      "vikunja_project.test",
				ImportState:       true,
				ImportStateVerify: true,
			},
		},
	})
}

func TestAccProjectResourceImportRejectsBadID(t *testing.T) {
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:        testAccProjectConfig,
				ResourceName:  "vikunja_project.test",
				ImportState:   true,
				ImportStateId: "not-a-number",
				ExpectError:   regexp.MustCompile(`Invalid import id`),
			},
		},
	})
}

const testAccProjectDataSourceConfig = `
resource "vikunja_project" "test" {
  title       = "tfacc lookup"
  description = "found by the data source"
}

data "vikunja_project" "by_id" {
  id = vikunja_project.test.id
}

# depends_on delays the read until the project exists.
data "vikunja_project" "by_title" {
  title      = "tfacc lookup"
  depends_on = [vikunja_project.test]
}
`

func TestAccProjectDataSource(t *testing.T) {
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             testAccCheckProjectDestroyed,
		Steps: []resource.TestStep{
			{
				Config: testAccProjectDataSourceConfig,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrPair("data.vikunja_project.by_id", "id", "vikunja_project.test", "id"),
					resource.TestCheckResourceAttr("data.vikunja_project.by_id", "title", "tfacc lookup"),
					resource.TestCheckResourceAttr("data.vikunja_project.by_id", "description", "found by the data source"),
					resource.TestCheckResourceAttrPair("data.vikunja_project.by_title", "id", "vikunja_project.test", "id"),
					resource.TestCheckResourceAttr("data.vikunja_project.by_title", "description", "found by the data source"),
				),
			},
		},
	})
}

func TestAccProjectDataSourceNotFound(t *testing.T) {
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:      `data "vikunja_project" "missing" { title = "tfacc no such project" }`,
				ExpectError: regexp.MustCompile(`Project not found`),
			},
		},
	})
}

// TestConfigureBadPasswordLeaksNothing checks what the diagnostic may not
// contain; this test checks that the real server's answer becomes a login
// diagnostic.
func TestAccProviderBadPassword(t *testing.T) {
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: `
provider "vikunja" {
  password = "definitely-not-the-password"
}

data "vikunja_project" "any" {
  id = 1
}
`,
				ExpectError: regexp.MustCompile(`Vikunja login failed`),
			},
		},
	})
}
