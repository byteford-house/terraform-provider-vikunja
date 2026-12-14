# vikunja_project_view (resource)

A view of a Vikunja project: `list`, `gantt`, `table` or `kanban`.

## Default views

Vikunja creates four views with every new project: List (with the filter
`done = false`), Gantt, Table and Kanban. The provider does not touch them and
does not try to hide them: `vikunja_project` does not manage views, and
`vikunja_project_view` always creates one more view. A project that is created
by Terraform and has one `vikunja_project_view` therefore has five views.

To manage one of the default views (rename it, change its filter or position),
import it with `terraform import`; to find its id, open the view in the web UI
and read it from the address, or ask the API: `GET /api/v1/projects/<id>/views`.
Destroying an imported view deletes it in Vikunja.

A new `kanban` view gets three buckets (To-Do, Doing, Done) from Vikunja, with
To-Do as the default bucket and Done as the done bucket. They are not
Terraform resources unless you import them, see `vikunja_kanban_bucket`. To
choose other default and done buckets, set `is_default_bucket` and
`is_done_bucket` on buckets you declare there.

## Example

```hcl
resource "vikunja_project" "home" {
  title = "Home lab"
}

resource "vikunja_project_view" "open" {
  project_id = vikunja_project.home.id
  title      = "Open tasks"
  view_kind  = "list"
  filter     = "done = false"
}

resource "vikunja_project_view" "board" {
  project_id = vikunja_project.home.id
  title      = "Board"
  view_kind  = "kanban"
}
```

(also in `examples/resources/vikunja_project_view/resource.tf`)

## Arguments

- `project_id` (number, required): id of the project. Changing it replaces the
  view.
- `title` (string, required): 1 to 250 characters.
- `view_kind` (string, required): `list`, `gantt`, `table` or `kanban`.
  Changing it replaces the view.
- `filter` (string, optional): filter query that selects the tasks shown in the
  view, for example `done = false`; see <https://vikunja.io/docs/filters>.
  Default: empty (no filter). Only the query is managed; other filter settings
  of the view are reset when it is updated.
- `position` (number, optional): position among the project's views, ascending.
  Vikunja picks one when unset.

## Attributes

- `id` (string): `<project_id>/<view_id>`, the same as the import id.
- `view_id` (number): numeric id of the view. Use it as `view_id` of a
  `vikunja_kanban_bucket`.
- `default_bucket_id` (number): kanban views only; the bucket that receives new
  tasks. Read-only here: Vikunja sets it to To-Do on a new view, and a
  `vikunja_kanban_bucket` with `is_default_bucket = true` changes it. Null for
  other kinds, and for a kanban view that has none (Vikunja resets it when that
  bucket is deleted).
- `done_bucket_id` (number): kanban views only; the bucket whose tasks count as
  done. Read-only here: Vikunja sets it to Done on a new view, and a
  `vikunja_kanban_bucket` with `is_done_bucket = true` changes it. Null for
  other kinds, and for a kanban view that has none.

A bucket that is marked in the same apply changes the view after the view
resource was applied, so these two attributes show the new bucket at the next
refresh (the next `terraform plan` or `apply`), not in the apply that moved it.
The plan stays empty. They are not arguments because a bucket needs the
`view_id` of its view: a view that pointed at a bucket would be a dependency
cycle.

## Import

Import id: `<project_id>/<view_id>`, two numeric ids separated by a slash.

```sh
terraform import vikunja_project_view.board 12/34
```

Any other format (`12`, `12/34/56`, `a/b`, a zero or negative id) fails with an
"Invalid import id" error that names the expected format.

A view that was deleted outside Terraform disappears from the state on the next
refresh. Destroying the resource deletes the view; the project itself is
managed by `vikunja_project`.
