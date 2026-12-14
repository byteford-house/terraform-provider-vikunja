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

## Default and done bucket

A kanban view has a default bucket (it receives new tasks) and a done bucket
(tasks moved there count as done, and tasks marked done move there). Vikunja
sets them to To-Do and Done when it creates the view. To choose other buckets
declare them on the buckets themselves:

- `is_default_bucket = true` makes the bucket the view's default bucket.
- `is_done_bucket = true` makes it the view's done bucket.

The markers are on the bucket and not on `vikunja_project_view` on purpose: a
bucket needs the `view_id` of its view, so a view that pointed at a bucket
would be a dependency cycle. `vikunja_project_view` shows the result in its
read-only `default_bucket_id` and `done_bucket_id`.

Rules:

- A bucket can have both markers.
- Mark at most one bucket per view and marker. The provider cannot see the
  other buckets while it validates one, so two buckets of a view that are both
  marked default (or both done) are not rejected at plan time. Both are
  applied, the one applied last wins, and the other bucket's flag is then
  reported as changed at the next refresh, so the plan is never empty. Remove
  one of the flags.
- `false` and unset mean the same: the provider does not touch that setting of
  the view. It stays where it is (To-Do and Done on a new view) until another
  bucket is marked true. Removing a marker from the configuration therefore
  does not move the view's setting back; mark another bucket to move it.
- Moving a marker to another bucket is a normal apply: the new bucket sets the
  view, the old one just loses its flag in state.
- If the view's setting is changed outside Terraform (web UI) so that it no
  longer points at a bucket that is marked true, the next refresh reports the
  flag as `false` and the plan shows the change; applying it sets the view
  back.
- Destroying the marked bucket deletes it, and Vikunja resets that setting on
  the view (the view then has no default or done bucket, and
  `vikunja_project_view` shows `null` for it after the next refresh). Apply and
  plan keep working. Mark another bucket first if the view needs one.
- Marking a bucket updates the view with the view as Vikunja returned it and
  only the bucket id changed, so the title, filter and position that
  `vikunja_project_view` manages are kept.
- Both attributes are write-only configuration, not something the bucket API
  returns: an imported bucket has them null, and Terraform shows no change for
  state written before they existed.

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

# Make "Backlog" the bucket that receives new tasks and "Finished" the one that
# counts as done, instead of Vikunja's To-Do and Done.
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
- `is_default_bucket` (bool, optional): make this bucket the view's default
  bucket (`default_bucket_id`), the one that receives new tasks. Unset or
  `false`: the view's setting is not touched. See "Default and done bucket".
- `is_done_bucket` (bool, optional): make this bucket the view's done bucket
  (`done_bucket_id`), the one whose tasks count as done. Unset or `false`: the
  view's setting is not touched. See "Default and done bucket".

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
