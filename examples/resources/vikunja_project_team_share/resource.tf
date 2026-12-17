resource "vikunja_project" "home" {
  title = "Home lab"
}

resource "vikunja_team" "ops" {
  name = "Ops"
}

# Give every member of the team access to the project. The permission is 0 read
# only (the default), 1 read and write, or 2 admin, and can be changed in place.
resource "vikunja_project_team_share" "ops" {
  project_id = vikunja_project.home.id
  team_id    = vikunja_team.ops.id
  permission = 1
}
