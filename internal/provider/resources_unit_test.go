package provider

import (
	"context"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/resource"
)

func TestSplitImportID(t *testing.T) {
	for _, tc := range []struct {
		in      string
		parent  int64
		key     string
		wantErr bool
	}{
		{"3/alice", 3, "alice", false},
		{"3/a/b", 3, "a/b", false}, // only the first slash splits
		{"12/7", 12, "7", false},
		{"", 0, "", true},
		{"3", 0, "", true},
		{"3/", 0, "", true},
		{"/alice", 0, "", true},
		{"x/alice", 0, "", true},
		{"0/alice", 0, "", true},
		{"-1/alice", 0, "", true},
	} {
		parent, key, err := splitImportID(tc.in)
		if (err != nil) != tc.wantErr || parent != tc.parent || key != tc.key {
			t.Errorf("splitImportID(%q) = %d, %q, %v", tc.in, parent, key, err)
		}
	}
	for in, ok := range map[string]bool{"3/7": true, "3/alice": false, "3/0": false, "3/-1": false, "3": false} {
		if _, _, err := splitNumericImportID(in); (err == nil) != ok {
			t.Errorf("splitNumericImportID(%q) error = %v, want ok = %v", in, err, ok)
		}
	}
}

// Every resource has a valid schema (framework rules such as "a default
// needs computed") and the expected type name, and is registered.
func TestResourcesAreRegisteredWithValidSchemas(t *testing.T) {
	ctx := context.Background()
	want := map[string]bool{
		"vikunja_project":            false,
		"vikunja_project_webhook":    false,
		"vikunja_team":               false,
		"vikunja_team_member":        false,
		"vikunja_project_share":      false,
		"vikunja_project_user_share": false,
		"vikunja_project_team_share": false,
		"vikunja_project_view":       false,
		"vikunja_kanban_bucket":      false,
		"vikunja_label":              false,
		"vikunja_user":               false,
		"vikunja_bot_user":           false,
		"vikunja_api_token":          false,
	}
	// Vikunja shows a token value only when it creates the token: no import.
	noImport := map[string]bool{"vikunja_api_token": true}
	for _, newResource := range (&vikunjaProvider{}).Resources(ctx) {
		r := newResource()
		var meta resource.MetadataResponse
		r.Metadata(ctx, resource.MetadataRequest{ProviderTypeName: "vikunja"}, &meta)
		if _, ok := want[meta.TypeName]; !ok {
			t.Errorf("unexpected resource %q", meta.TypeName)
		}
		want[meta.TypeName] = true
		var s resource.SchemaResponse
		r.Schema(ctx, resource.SchemaRequest{}, &s)
		if diags := s.Schema.ValidateImplementation(ctx); diags.HasError() {
			t.Errorf("%s: invalid schema: %v", meta.TypeName, diags)
		}
		if _, ok := r.(resource.ResourceWithImportState); ok == noImport[meta.TypeName] {
			t.Errorf("%s: import support = %v, want %v", meta.TypeName, ok, !noImport[meta.TypeName])
		}
	}
	for name, seen := range want {
		if !seen {
			t.Errorf("%s is not registered in Resources()", name)
		}
	}
}

// Values the API never returns, or only needs to be secret, must be
// sensitive so that plan output hides them.
func TestSecretAttributesAreSensitive(t *testing.T) {
	ctx := context.Background()
	sensitive := map[string][]string{
		"vikunja_project_webhook": {"secret", "basic_auth_user", "basic_auth_password"},
		"vikunja_project_share":   {"password", "hash"},
		"vikunja_user":            {"password"},
		"vikunja_api_token":       {"password", "token"},
	}
	for _, newResource := range (&vikunjaProvider{}).Resources(ctx) {
		r := newResource()
		var meta resource.MetadataResponse
		r.Metadata(ctx, resource.MetadataRequest{ProviderTypeName: "vikunja"}, &meta)
		var s resource.SchemaResponse
		r.Schema(ctx, resource.SchemaRequest{}, &s)
		secret := map[string]bool{}
		for _, name := range sensitive[meta.TypeName] {
			secret[name] = true
			if a, ok := s.Schema.Attributes[name]; !ok || !a.IsSensitive() {
				t.Errorf("%s.%s must be sensitive", meta.TypeName, name)
			}
		}
		for name, a := range s.Schema.Attributes {
			if a.IsSensitive() && !secret[name] {
				t.Errorf("%s.%s is sensitive but not listed (update the README too)", meta.TypeName, name)
			}
		}
	}
}

func TestWebhookLifecycle(t *testing.T) {
	_, c := newFakeAPI(t)
	h := newHarness(t, NewWebhookResource(), c)

	plan := func(events []string, target string) map[string]any {
		return map[string]any{
			"project_id": 1, "target_url": target, "events": events,
			"secret": "s3cret", "basic_auth_user": "bob", "basic_auth_password": "pw",
		}
	}
	// Two filler webhooks first, so that ours is on the second page of the list.
	h.mustCreate(h.object(plan([]string{"task.created"}, "https://example.com/a")))
	h.mustCreate(h.object(plan([]string{"task.created"}, "https://example.com/b")))
	state := h.mustCreate(h.object(plan([]string{"task.created"}, "https://example.com/c")))
	eq(t, "id", h.attr(state, "id"), "1/3")
	eq(t, "webhook_id", h.attr(state, "webhook_id"), 3)
	eq(t, "secret kept from the plan", h.attr(state, "secret"), "s3cret")

	// Read finds it on page 2 and keeps the write-only values: the API never returns them.
	state = h.mustRead(state)
	eq(t, "target_url", h.attr(state, "target_url"), "https://example.com/c")
	eq(t, "events", h.attr(state, "events"), []string{"task.created"})
	eq(t, "secret after read", h.attr(state, "secret"), "s3cret")
	eq(t, "basic_auth_password after read", h.attr(state, "basic_auth_password"), "pw")

	// Update changes the events only.
	newPlan := plan([]string{"task.created", "task.updated"}, "https://example.com/c")
	newPlan["id"], newPlan["webhook_id"] = "1/3", 3
	state = h.mustUpdate(h.object(newPlan), state)
	eq(t, "events after update", h.attr(state, "events"), []string{"task.created", "task.updated"})
	eq(t, "secret after update", h.attr(state, "secret"), "s3cret")
	state = h.mustRead(state)
	eq(t, "events after read", h.attr(state, "events"), []string{"task.created", "task.updated"})

	h.mustDelete(state)
	h.mustDelete(state) // already gone: not an error
	gone, errs := h.read(state)
	if errs != "" || !gone.IsNull() {
		t.Errorf("read of a deleted webhook = %v, %q; want the resource removed", gone, errs)
	}
}

func TestWebhookReadOfMissingProjectRemovesIt(t *testing.T) {
	_, c := newFakeAPI(t)
	h := newHarness(t, NewWebhookResource(), c)
	state := h.object(map[string]any{
		"id": "9/1", "project_id": 9, "webhook_id": 1, "target_url": "https://example.com", "events": []string{"task.created"},
	})
	got, errs := h.read(state)
	if errs != "" || !got.IsNull() {
		t.Errorf("read = %v, %q; want the resource removed", got, errs)
	}
}

func TestWebhookCreateRejection(t *testing.T) {
	_, c := newFakeAPI(t)
	h := newHarness(t, NewWebhookResource(), c)
	// Project 9 does not exist on the fake; the diagnostic carries the status.
	_, errs := h.create(h.object(map[string]any{"project_id": 9, "target_url": "https://example.com", "events": []string{"task.created"}}))
	if !strings.Contains(errs, "Creating webhook failed") || !strings.Contains(errs, "HTTP 4") {
		t.Errorf("create error = %q", errs)
	}
}

func TestWebhookImport(t *testing.T) {
	_, c := newFakeAPI(t)
	h := newHarness(t, NewWebhookResource(), c)
	st, errs := h.importState("1/3")
	if errs != "" {
		t.Fatal(errs)
	}
	eq(t, "project_id", h.attr(st, "project_id"), 1)
	eq(t, "webhook_id", h.attr(st, "webhook_id"), 3)
	for _, bad := range []string{"3", "a/b", "1/x", "1/0", ""} {
		if _, errs := h.importState(bad); !strings.Contains(errs, "Invalid import id") {
			t.Errorf("import %q: error = %q", bad, errs)
		}
	}
}

func TestTeamLifecycle(t *testing.T) {
	_, c := newFakeAPI(t)
	h := newHarness(t, NewTeamResource(), c)

	state := h.mustCreate(h.object(map[string]any{"name": "ops", "description": "", "is_public": false}))
	eq(t, "id", h.attr(state, "id"), 1)

	plan := h.object(map[string]any{"id": 1, "name": "ops renamed", "description": "d", "is_public": true})
	state = h.mustUpdate(plan, state)
	state = h.mustRead(state)
	eq(t, "name", h.attr(state, "name"), "ops renamed")
	eq(t, "description", h.attr(state, "description"), "d")
	eq(t, "is_public", h.attr(state, "is_public"), true)

	h.mustDelete(state)
	h.mustDelete(state) // already gone: not an error
	// Vikunja answers 403 for a missing team; Read must still see "gone".
	gone, errs := h.read(state)
	if errs != "" || !gone.IsNull() {
		t.Errorf("read of a deleted team = %v, %q; want the resource removed", gone, errs)
	}
}

func TestGetTeamForbidden(t *testing.T) {
	f, c := newFakeAPI(t)
	h := newHarness(t, NewTeamResource(), c)
	h.mustCreate(h.object(map[string]any{"name": "ops", "description": "", "is_public": false}))
	ctx := context.Background()

	if team, err := getTeam(ctx, c, 1); err != nil || team == nil {
		t.Fatalf("getTeam(existing) = %v, %v", team, err)
	}
	// 403 for a team GET /teams does not list: gone.
	if team, err := getTeam(ctx, c, 12345); err != nil || team != nil {
		t.Errorf("getTeam(missing) = %v, %v; want nil, nil", team, err)
	}
	// 403 for a team GET /teams does list: a real permission problem.
	f.forbidTeam = map[int]bool{1: true}
	if team, err := getTeam(ctx, c, 1); err == nil || team != nil || !strings.Contains(err.Error(), "HTTP 403") {
		t.Errorf("getTeam(forbidden but listed) = %v, %v; want an HTTP 403 error", team, err)
	}
}

func TestTeamImportRejectsBadID(t *testing.T) {
	_, c := newFakeAPI(t)
	h := newHarness(t, NewTeamResource(), c)
	for _, bad := range []string{"", "x", "0", "-3", "1/2"} {
		if _, errs := h.importState(bad); !strings.Contains(errs, "Invalid import id") {
			t.Errorf("import %q: error = %q", bad, errs)
		}
	}
	st, errs := h.importState("5")
	if errs != "" {
		t.Fatal(errs)
	}
	eq(t, "id", h.attr(st, "id"), 5)
}

func TestTeamMemberLifecycle(t *testing.T) {
	f, c := newFakeAPI(t)
	teams := newHarness(t, NewTeamResource(), c)
	teams.mustCreate(teams.object(map[string]any{"name": "ops", "description": "", "is_public": false}))
	h := newHarness(t, NewTeamMemberResource(), c)

	// The fake ignores the admin flag on add (as Vikunja may), so the
	// provider has to toggle it.
	state := h.mustCreate(h.object(map[string]any{"team_id": 1, "username": "alice", "admin": true}))
	eq(t, "id", h.attr(state, "id"), "1/alice")
	eq(t, "admin", h.attr(state, "admin"), true)
	if h.attr(state, "user_id") == nil {
		t.Error("user_id is not set")
	}
	eq(t, "admin in the API", f.teams[1].member("alice")["admin"], true)

	// A member created with admin = false is not toggled.
	before := len(f.requests)
	bob := h.mustCreate(h.object(map[string]any{"team_id": 1, "username": "bob", "admin": false}))
	eq(t, "bob admin", h.attr(bob, "admin"), false)
	for _, r := range f.requests[before:] {
		if strings.HasSuffix(r, "/admin") {
			t.Errorf("unexpected toggle: %s", r)
		}
	}

	// Update: demote alice; an unchanged flag sends no toggle.
	plan := h.object(map[string]any{"id": "1/alice", "team_id": 1, "username": "alice", "admin": false})
	state = h.mustUpdate(plan, state)
	eq(t, "admin after update", h.attr(state, "admin"), false)
	eq(t, "admin in the API after update", f.teams[1].member("alice")["admin"], false)
	before = len(f.requests)
	h.mustUpdate(plan, state)
	for _, r := range f.requests[before:] {
		if strings.HasSuffix(r, "/admin") {
			t.Errorf("unexpected toggle: %s", r)
		}
	}

	state = h.mustRead(state)
	eq(t, "admin after read", h.attr(state, "admin"), false)

	// The provider's own user is in the team and is not touched.
	if f.teams[1].member("admin") == nil {
		t.Error("the creator disappeared")
	}

	h.mustDelete(state)
	h.mustDelete(state) // already gone: not an error
	gone, errs := h.read(state)
	if errs != "" || !gone.IsNull() {
		t.Errorf("read of a removed member = %v, %q; want the resource removed", gone, errs)
	}
	if f.teams[1].member("bob") == nil {
		t.Error("removing alice removed bob")
	}
}

func TestTeamMemberAddFailureIsReported(t *testing.T) {
	_, c := newFakeAPI(t)
	h := newHarness(t, NewTeamMemberResource(), c)
	// Team 7 does not exist on the fake.
	_, errs := h.create(h.object(map[string]any{"team_id": 7, "username": "alice", "admin": false}))
	if !strings.Contains(errs, "Adding team member failed") || !strings.Contains(errs, "HTTP 404") {
		t.Errorf("create error = %q", errs)
	}
}

func TestTeamMemberReadWhenTeamIsGone(t *testing.T) {
	_, c := newFakeAPI(t)
	h := newHarness(t, NewTeamMemberResource(), c)
	state := h.object(map[string]any{"id": "7/alice", "team_id": 7, "username": "alice", "user_id": 3, "admin": false})
	gone, errs := h.read(state)
	if errs != "" || !gone.IsNull() {
		t.Errorf("read = %v, %q; want the resource removed", gone, errs)
	}
}

func TestTeamMemberDeleteWhenTeamIsGone(t *testing.T) {
	_, c := newFakeAPI(t)
	h := newHarness(t, NewTeamMemberResource(), c)
	// The fake answers 404 for a team that does not exist.
	h.mustDelete(h.object(map[string]any{"id": "7/alice", "team_id": 7, "username": "alice", "user_id": 3, "admin": false}))
}

func TestTeamMemberImport(t *testing.T) {
	_, c := newFakeAPI(t)
	h := newHarness(t, NewTeamMemberResource(), c)
	st, errs := h.importState("4/alice")
	if errs != "" {
		t.Fatal(errs)
	}
	eq(t, "team_id", h.attr(st, "team_id"), 4)
	eq(t, "username", h.attr(st, "username"), "alice")
	for _, bad := range []string{"alice", "x/alice", "4/", ""} {
		if _, errs := h.importState(bad); !strings.Contains(errs, "Invalid import id") {
			t.Errorf("import %q: error = %q", bad, errs)
		}
	}
}

func TestProjectShareLifecycle(t *testing.T) {
	f, c := newFakeAPI(t)
	h := newHarness(t, NewProjectShareResource(), c)

	state := h.mustCreate(h.object(map[string]any{
		"project_id": 1, "name": "guests", "permission": 1, "password": "pw",
	}))
	eq(t, "id", h.attr(state, "id"), "1/1")
	eq(t, "share_id", h.attr(state, "share_id"), 1)
	eq(t, "hash", h.attr(state, "hash"), "hash1")
	eq(t, "sharing_type", h.attr(state, "sharing_type"), 2)
	eq(t, "permission", h.attr(state, "permission"), 1)
	eq(t, "password kept from the plan", h.attr(state, "password"), "pw")

	// Read keeps the write-only password.
	state = h.mustRead(state)
	eq(t, "password after read", h.attr(state, "password"), "pw")
	eq(t, "hash after read", h.attr(state, "hash"), "hash1")

	// A share without a password.
	open := h.mustCreate(h.object(map[string]any{"project_id": 1, "name": "", "permission": 0}))
	eq(t, "sharing_type without password", h.attr(open, "sharing_type"), 1)
	eq(t, "password without password", h.attr(open, "password"), nil)
	if body, ok := f.shares[2]["name"]; !ok || body != "" {
		t.Errorf("an empty name must be sent as an empty string, got %v", f.shares[2]["name"])
	}

	h.mustDelete(state)
	h.mustDelete(state) // already gone: not an error
	gone, errs := h.read(state)
	if errs != "" || !gone.IsNull() {
		t.Errorf("read of a deleted share = %v, %q; want the resource removed", gone, errs)
	}
	if _, errs := h.update(state, state); !strings.Contains(errs, "cannot be updated") {
		t.Errorf("update must refuse, got %q", errs)
	}
}

func TestProjectShareImport(t *testing.T) {
	_, c := newFakeAPI(t)
	h := newHarness(t, NewProjectShareResource(), c)
	st, errs := h.importState("1/5")
	if errs != "" {
		t.Fatal(errs)
	}
	eq(t, "project_id", h.attr(st, "project_id"), 1)
	eq(t, "share_id", h.attr(st, "share_id"), 5)
	for _, bad := range []string{"5", "1/x", "x/1", "1/0", ""} {
		if _, errs := h.importState(bad); !strings.Contains(errs, "Invalid import id") {
			t.Errorf("import %q: error = %q", bad, errs)
		}
	}
}
