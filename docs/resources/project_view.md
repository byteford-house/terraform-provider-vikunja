# vikunja_project_view (resource)

A view of a Vikunja project: `list`, `gantt`, `table` or `kanban`.

## Default views

Vikunja creates four views with every new project: List (with the filter
`done = false`), Gantt, Table and Kanban. By default the provider keeps them:
`vikunja_project_view` always creates one more view, so a project that is
created by Terraform and has one `vikunja_project_view` has five views.

To get only the views Terraform declares, set `delete_default_views = true` on
the `vikunja_project` (see the README, section `vikunja_project`). The provider
then deletes the four views right after it creates the project, before any
`vikunja_project_view` exists, so the declared views are never touched. A
project with four `vikunja_project_view` resources (list, gantt, table,
kanban) and that option has exactly four views. Vikunja lets a project have no
view, so nothing has to be kept in between.

To manage one of the default views instead (rename it, change its filter or
position), import it with `terraform import`; to find its id, open the view in
the web UI and read it from the address, or ask the API:
`GET /api/v1/projects/<id>/views`. Destroying an imported view deletes it in
Vikunja.

A new `kanban` view gets three buckets (To-Do, Doing, Done) from Vikunja, with
To-Do as the default bucket and Done as the done bucket. By default they are
kept and are not Terraform resources unless you import them, see
`vikunja_kanban_bucket`. To choose other default and done buckets, set
`is_default_bucket` and `is_done_bucket` on buckets you declare there. To get
only the buckets Terraform declares, set
`delete_default_buckets = true` on the kanban view:

```hcl
resource "vikunja_project_view" "board" {
  project_id             = vikunja_project.home.id
  title                  = "Board"
  view_kind              = "kanban"
  delete_default_buckets = true
}
```

Vikunja refuses to delete the last bucket of a view, and the buckets are
created after the view, so the view resource cannot delete the defaults itself.
The first `vikunja_kanban_bucket` that is created in the view, in the same
`terraform apply`, deletes them once its own bucket exists. Every further
bucket of the view only adds itself. The provider notes the default buckets in
memory between the creation of the view and that of its first bucket, so the
view and its buckets must be created in the same apply (the normal case, since
the buckets refer to `view_id`). A view with the option and no
`vikunja_kanban_bucket` keeps its three buckets, because Vikunja keeps the last
bucket of a view.

When Vikunja deletes the view's default or done bucket it resets that setting
on the view, so after the defaults are gone `default_bucket_id` and
`done_bucket_id` are null (the state of the view shows the change on the next
refresh) until a bucket is set as the default or done bucket. Mark a bucket you
declare with `is_default_bucket` / `is_done_bucket` on `vikunja_kanban_bucket`
to set them again: the first bucket of the view deletes the defaults first and
then sets its markers, so the view ends with the buckets you marked.

Both options (`delete_default_views` and `delete_default_buckets`) act only
when the resource is created. Setting them on an existing or imported view or
project deletes nothing, `Read` and `Update` never delete anything, they do not
replace the resource, and a configuration that does not set them plans no
change.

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
- `delete_default_buckets` (bool, optional): kanban views only (any other
  `view_kind` is rejected). When `true`, the three buckets Vikunja creates with
  the view (To-Do, Doing, Done) are deleted in the same apply by the first
  `vikunja_kanban_bucket` created in the view. Acts only when the view is
  created. Default: unset, which keeps the buckets.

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
