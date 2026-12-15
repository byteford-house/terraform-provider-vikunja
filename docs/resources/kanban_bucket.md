# vikunja_kanban_bucket (resource)

A bucket (column) of a kanban view.

## Default buckets

Vikunja creates three buckets, To-Do, Doing and Done (positions 100, 200 and
300), with every kanban view. That includes the Kanban view that comes with a
new project and every `vikunja_project_view` of kind `kanban`. By default the
provider keeps them: `vikunja_kanban_bucket` always creates one more bucket,
so a kanban view with two `vikunja_kanban_bucket` resources has five buckets.
A bucket without `position` goes to the right of the existing ones.

To get only the buckets Terraform declares, set `delete_default_buckets = true`
on the `vikunja_project_view` (kanban views only; see `project_view.md`). Vikunja
refuses to delete the last bucket of a view (HTTP 412), and the buckets are
created after the view, so the first `vikunja_kanban_bucket` created in that
view deletes the three defaults once its own bucket exists, in the same
`terraform apply`. The view then has exactly the declared buckets. This
happens only when the view is created: a view that already exists, or that was
imported, keeps its buckets whatever the option says, and a bucket created in
it deletes nothing. The Kanban view that comes with a new project is not a
`vikunja_project_view`, so the option does not reach it; use
`delete_default_views` on the project and declare the kanban view instead.
Vikunja resets the view's default and done bucket when their buckets are
deleted; `vikunja_project_view` shows `default_bucket_id` and `done_bucket_id`
as null on the next refresh.

To manage a default bucket instead (rename it, set a limit), import it with
`terraform import`. Destroying an imported bucket deletes it in Vikunja. If it
is the view's default or done bucket, Vikunja resets that setting on the view,
and `vikunja_project_view` shows the change on the next refresh.

Vikunja refuses to delete the last bucket of a view (HTTP 412). When every
bucket of a view is a Terraform resource, as with `delete_default_buckets`, a
destroy reaches that last bucket. The provider then removes the bucket from the
state with a warning instead of failing: the bucket stays in Vikunja and goes
with the view, which Terraform deletes next. If you remove only some of the
buckets from the configuration, they are deleted; if you remove the last one
and keep the view, it stays in Vikunja untracked (the warning says so).

## Example

```hcl
resource "vikunja_project_view" "board" {
  project_id = vikunja_project.home.id
  title      = "Board"
  view_kind  = "kanban"
}

resource "vikunja_kanban_bucket" "review" {
  project_id = vikunja_project.home.id
  view_id    = vikunja_project_view.board.view_id
  title      = "Review"
  limit      = 3
}
```

(also in `examples/resources/vikunja_kanban_bucket/resource.tf`)

## Arguments

- `project_id` (number, required): id of the project the view belongs to.
  Changing it replaces the bucket.
- `view_id` (number, required): id of the kanban view (`view_id` of a
  `vikunja_project_view`). Changing it replaces the bucket.
- `title` (string, required): title of the bucket.
- `limit` (number, optional): maximum number of tasks in the bucket; `0` (the
  default) is no limit.
- `position` (number, optional): position in the view, ascending from left to
  right. Vikunja picks one when unset.

## Attributes

- `id` (string): `<project_id>/<view_id>/<bucket_id>`, the same as the import
  id.
- `bucket_id` (number): numeric id of the bucket.

## Import

Import id: `<project_id>/<view_id>/<bucket_id>`, three numeric ids separated by
slashes.

```sh
terraform import vikunja_kanban_bucket.review 12/34/56
```

Any other format (`12/34`, `12/34/56/78`, `a/b/c`, a zero or negative id) fails
with an "Invalid import id" error that names the expected format.

Vikunja has no endpoint that returns a single bucket, so the provider reads a
bucket by listing the buckets of its view and picking the id (the list is not
paginated). A bucket that was deleted outside Terraform disappears from the
state on the next refresh.
