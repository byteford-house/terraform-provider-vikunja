resource "vikunja_project" "home" {
  title = "Home lab"
}

# Give a user (who must already exist) access to the project. The permission is
# 0 read only (the default), 1 read and write, or 2 admin, and can be changed
# in place.
resource "vikunja_project_user_share" "bot" {
  project_id = vikunja_project.home.id
  username   = "bot-dev"
  permission = 1
}

# Sharing with the owner of the project fails: Vikunja answers 409, "This user
# already has access to this project."
