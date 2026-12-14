resource "vikunja_project" "home" {
  title = "Home lab"
}

# An extra list view that hides finished tasks. The four views Vikunja creates
# with the project (List, Gantt, Table, Kanban) stay as they are.
resource "vikunja_project_view" "open" {
  project_id = vikunja_project.home.id
  title      = "Open tasks"
  view_kind  = "list"
  filter     = "done = false"
}

# An extra kanban view. Vikunja gives it the buckets To-Do, Doing and Done.
resource "vikunja_project_view" "board" {
  project_id = vikunja_project.home.id
  title      = "Board"
  view_kind  = "kanban"
}
