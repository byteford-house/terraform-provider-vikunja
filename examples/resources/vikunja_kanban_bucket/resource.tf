resource "vikunja_project" "home" {
  title = "Home lab"
}

resource "vikunja_project_view" "board" {
  project_id = vikunja_project.home.id
  title      = "Board"
  view_kind  = "kanban"
}

# Two more buckets next to the To-Do, Doing and Done that Vikunja creates
# with the kanban view; they go to the right of those.
resource "vikunja_kanban_bucket" "review" {
  project_id = vikunja_project.home.id
  view_id    = vikunja_project_view.board.view_id
  title      = "Review"
  limit      = 3 # at most 3 tasks; 0 (the default) is no limit
}

resource "vikunja_kanban_bucket" "blocked" {
  project_id = vikunja_project.home.id
  view_id    = vikunja_project_view.board.view_id
  title      = "Blocked"
}

# Choose which bucket receives new tasks and which one counts as done, instead
# of Vikunja's To-Do and Done. Mark at most one bucket per view and marker.
resource "vikunja_kanban_bucket" "backlog" {
  project_id        = vikunja_project.home.id
  view_id           = vikunja_project_view.board.view_id
  title             = "Backlog"
  is_default_bucket = true
}

resource "vikunja_kanban_bucket" "finished" {
  project_id     = vikunja_project.home.id
  view_id        = vikunja_project_view.board.view_id
  title          = "Finished"
  is_done_bucket = true
}

# A board that has only the buckets declared here: delete_default_buckets makes
# the first bucket below delete To-Do, Doing and Done in the same apply. It acts
# only when the view is created.
resource "vikunja_project_view" "triage" {
  project_id             = vikunja_project.home.id
  title                  = "Triage"
  view_kind              = "kanban"
  delete_default_buckets = true
}

resource "vikunja_kanban_bucket" "inbox" {
  project_id = vikunja_project.home.id
  view_id    = vikunja_project_view.triage.view_id
  title      = "Inbox"
}

resource "vikunja_kanban_bucket" "later" {
  project_id = vikunja_project.home.id
  view_id    = vikunja_project_view.triage.view_id
  title      = "Later"
}
