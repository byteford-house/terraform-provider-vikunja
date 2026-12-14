# vikunja_label (resource)

A Vikunja label. Labels belong to the user the provider logs in as.

## Default views and buckets

Labels have none: a label is not part of a project, and the provider does not
expect Vikunja to create any with a project; `vikunja_label` always creates a
new label. (The default views and buckets that Vikunja creates with a project are
described in `vikunja_project_view` and `vikunja_kanban_bucket`.)

## Example

```hcl
resource "vikunja_label" "bug" {
  title       = "bug"
  description = "Something is broken"
  hex_color   = "ff0000"
}
```

(also in `examples/resources/vikunja_label/resource.tf`)

## Arguments

- `title` (string, required): 1 to 250 characters.
- `description` (string, optional): default empty.
- `hex_color` (string, optional): six hex digits without a leading `#`, for
  example `ff0000`. Default empty.

## Attributes

- `id` (number): numeric id of the label.

## Import

Import id: the numeric label id.

```sh
terraform import vikunja_label.bug 3
```

Anything that is not a positive number fails with an "Invalid import id" error.

A label that was deleted outside Terraform disappears from the state on the next
refresh. Vikunja v2.8.0 answers HTTP 403 (not 404) for a label id that does not
exist, so on a 403 the provider looks for the id in `GET /labels` (your own
labels): a label that is not listed is treated as gone, a listed one is
reported as a permission error, and a failing list is an error too. A label of
another user, which you cannot list, therefore counts as gone.

Vikunja documents the label update as `PUT /labels/{id}`, but its router
serves it as `POST /labels/{id}` (v2.8.0); the provider uses POST, see the
`fixups` table in `tools/convert-spec/main.go`.
