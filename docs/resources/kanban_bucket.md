# vikunja_kanban_bucket (resource)

A bucket (column) of a kanban view.

## Default buckets

Vikunja creates three buckets, To-Do, Doing and Done (positions 100, 200 and
300), with every kanban view. That includes the Kanban view that comes with a
new project and every `vikunja_project_view` of kind `kanban`. The provider
leaves them alone: `vikunja_kanban_bucket` always creates one more bucket, so
a kanban view with two `vikunja_kanban_bucket` resources has five buckets.
A bucket without `position` goes to the right of the existing ones.

To manage a default bucket (rename it, set a limit), import it with
`terraform import`. Destroying an imported bucket deletes it in Vikunja. If it
is the view's default or done bucket, Vikunja resets that setting on the view,
and `vikunja_project_view` shows the change on the next refresh.

Vikunja refuses to delete the last bucket of a view (HTTP 412). If you manage
every bucket of a view with Terraform, destroy the view (or keep one bucket)
instead of removing all buckets.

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
