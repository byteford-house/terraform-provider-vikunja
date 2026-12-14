package provider

import (
	"context"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// These tests run vikunja_user against the fake API (newFakeAPI). The real
// /admin/users routes need a Vikunja Pro licence, so the user resource is not
// covered by the acceptance tests.

const userPassword = "pw-bot-1"

func userPlan(extra map[string]any) map[string]any {
	m := map[string]any{
		"username": "bot", "email": "bot@example.com", "password": userPassword,
		"name": "", "is_admin": false, "disabled": false,
	}
	for k, v := range extra {
		m[k] = v
	}
	return m
}

// requestsSince lists the requests the fake saw after the first n.
func (f *fakeAPI) requestsSince(n int) []string { return f.requests[n:] }

func TestUserLifecycle(t *testing.T) {
	f, c := newFakeAPI(t)
	h := newHarness(t, NewUserResource(), c)

	// Two other users first: with the provider's own user that makes four, two
	// per page, so ours is on page 2 of the list.
	h.mustCreate(h.object(userPlan(map[string]any{"username": "f1", "email": "f1@example.com"})))
	h.mustCreate(h.object(userPlan(map[string]any{"username": "f2", "email": "f2@example.com"})))
	state := h.mustCreate(h.object(userPlan(map[string]any{"name": "Bot One"})))
	eq(t, "id", h.attr(state, "id"), 3)
	eq(t, "password in the state", h.attr(state, "password"), userPassword)

	// The user is created active, with the password, and without the email
	// confirmation step, so that it can log in at once.
	eq(t, "skip_email_confirm sent", f.lastCreate["skip_email_confirm"], true)
	eq(t, "password sent", f.lastCreate["password"], userPassword)
	eq(t, "name sent", f.lastCreate["name"], "Bot One")
	eq(t, "status in the API", f.users[3]["status"], 0)

	// A read right after create changes nothing in the state.
	before := len(f.requests)
	read := h.mustRead(state)
	if !read.Equal(state) {
		t.Errorf("read after create changed the state:\n got  %v\n want %v", read, state)
	}
	pages := 0
	for _, r := range f.requestsSince(before) {
		if r == "GET /api/v1/admin/users" {
			pages++
		}
	}
	eq(t, "list requests (the user is on page 2)", pages, 2)

	// is_admin is updated in place through the admin endpoint, and only that.
	plan := userPlan(map[string]any{"id": 3, "name": "Bot One", "is_admin": true})
	before = len(f.requests)
	state = h.mustUpdate(h.object(plan), state)
	eq(t, "requests of an is_admin update", f.requestsSince(before), []string{"PATCH /api/v1/admin/users/3/admin"})
	eq(t, "is_admin in the API", f.users[3]["is_admin"], true)
	eq(t, "is_admin in the state", h.attr(state, "is_admin"), true)
	eq(t, "password after update", h.attr(state, "password"), userPassword)
	if read := h.mustRead(state); !read.Equal(state) {
		t.Errorf("read after update changed the state:\n got  %v\n want %v", read, state)
	}

	// disabled goes through the status endpoint, 2 = disabled.
	plan["disabled"] = true
	before = len(f.requests)
	state = h.mustUpdate(h.object(plan), state)
	eq(t, "requests of a disabled update", f.requestsSince(before), []string{"PATCH /api/v1/admin/users/3/status"})
	eq(t, "status in the API", f.users[3]["status"], 2)
	eq(t, "disabled in the state", h.attr(h.mustRead(state), "disabled"), true)

	// Both at once, and back: admin first, then status.
	plan["disabled"], plan["is_admin"] = false, false
	before = len(f.requests)
	state = h.mustUpdate(h.object(plan), state)
	eq(t, "requests of a double update", f.requestsSince(before),
		[]string{"PATCH /api/v1/admin/users/3/admin", "PATCH /api/v1/admin/users/3/status"})
	eq(t, "status after re-enabling", f.users[3]["status"], 0)
	eq(t, "is_admin after demoting", f.users[3]["is_admin"], false)

	// Delete removes the user at once (mode=now); a second delete is no error.
	before = len(f.requests)
	h.mustDelete(state)
	eq(t, "requests of a delete", f.requestsSince(before), []string{"DELETE /api/v1/admin/users/3"})
	eq(t, "delete mode", f.lastDeleteMode, "now")
	if _, ok := f.users[3]; ok {
		t.Error("the user is still in the API")
	}
	h.mustDelete(state)
	gone, errs := h.read(state)
	if errs != "" || !gone.IsNull() {
		t.Errorf("read of a deleted user = %v, %q; want the resource removed", gone, errs)
	}
	if _, ok := f.users[adminUserID]; !ok {
		t.Error("the provider's own user disappeared")
	}
}

func TestUserCreateAdminAndDisabled(t *testing.T) {
	f, c := newFakeAPI(t)
	h := newHarness(t, NewUserResource(), c)
	state := h.mustCreate(h.object(userPlan(map[string]any{"is_admin": true, "disabled": true})))
	eq(t, "is_admin sent on create", f.lastCreate["is_admin"], true)
	eq(t, "status in the API", f.users[1]["status"], 2)
	if read := h.mustRead(state); !read.Equal(state) {
		t.Errorf("read after create changed the state:\n got  %v\n want %v", read, state)
	}
}

// A user that was created but could not be disabled must be in the state (so
// that Terraform replaces it) together with the error.
func TestUserCreateKeepsTheUserWhenDisablingFails(t *testing.T) {
	f, c := newFakeAPI(t)
	f.failStatus = true
	h := newHarness(t, NewUserResource(), c)
	state, errs := h.create(h.object(userPlan(map[string]any{"disabled": true})))
	if !strings.Contains(errs, "Disabling the new user failed") {
		t.Errorf("create error = %q", errs)
	}
	if state.IsNull() || h.attr(state, "id") != int64(1) {
		t.Errorf("the created user is not in the state: %v", state)
	}
}

// Changing anything but is_admin and disabled replaces the user: Vikunja has
// no update for it.
func TestUserOtherChangesReplace(t *testing.T) {
	_, c := newFakeAPI(t)
	h := newHarness(t, NewUserResource(), c)
	ctx := context.Background()

	stateAttrs := userPlan(map[string]any{"id": 3})
	state := h.object(stateAttrs)
	replaced := func(attr string, plan tftypes.Value, stateVal tftypes.Value) bool {
		t.Helper()
		a := h.schema.Attributes[attr].(schema.StringAttribute)
		str := func(obj tftypes.Value) types.String {
			if v := h.attr(obj, attr); v != nil {
				return types.StringValue(v.(string))
			}
			return types.StringNull()
		}
		req := planmodifier.StringRequest{
			State: tfsdk.State{Schema: h.schema, Raw: stateVal}, Plan: tfsdk.Plan{Schema: h.schema, Raw: plan},
			StateValue: str(stateVal), PlanValue: str(plan),
		}
		for _, m := range a.PlanModifiers {
			var resp planmodifier.StringResponse
			m.PlanModifyString(ctx, req, &resp)
			if resp.RequiresReplace {
				return true
			}
		}
		return false
	}
	for attr, value := range map[string]string{"username": "other", "email": "other@example.com", "name": "Other", "password": "pw-2"} {
		changed := userPlan(map[string]any{"id": 3})
		changed[attr] = value
		if !replaced(attr, h.object(changed), state) {
			t.Errorf("changing %s does not replace the user", attr)
		}
		if replaced(attr, state, state) {
			t.Errorf("an unchanged %s replaces the user", attr)
		}
	}
	// After an import the state has no password; taking the configured one
	// over must not replace the user.
	imported := userPlan(map[string]any{"id": 3})
	imported["password"] = nil
	if replaced("password", state, h.object(imported)) {
		t.Error("a password that is new to the state replaces the user")
	}

	// is_admin and disabled are updated in place.
	for _, attr := range []string{"is_admin", "disabled"} {
		if mods := h.schema.Attributes[attr].(schema.BoolAttribute).PlanModifiers; len(mods) != 0 {
			t.Errorf("%s has plan modifiers %v; it must update in place", attr, mods)
		}
	}
}

func TestUserImport(t *testing.T) {
	f, c := newFakeAPI(t)
	h := newHarness(t, NewUserResource(), c)
	h.mustCreate(h.object(userPlan(map[string]any{"is_admin": true, "name": "Bot"})))

	for _, bad := range []string{"", "x", "0", "-3", "1/2"} {
		if _, errs := h.importState(bad); !strings.Contains(errs, "Invalid import id") {
			t.Errorf("import %q: error = %q", bad, errs)
		}
	}
	imported, errs := h.importState("1")
	if errs != "" {
		t.Fatal(errs)
	}
	eq(t, "id", h.attr(imported, "id"), 1)

	// Read fills the state from the list; the password stays unknown.
	state := h.mustRead(imported)
	eq(t, "username", h.attr(state, "username"), "bot")
	eq(t, "email", h.attr(state, "email"), "bot@example.com")
	eq(t, "name", h.attr(state, "name"), "Bot")
	eq(t, "is_admin", h.attr(state, "is_admin"), true)
	eq(t, "disabled", h.attr(state, "disabled"), false)
	eq(t, "password", h.attr(state, "password"), nil)

	// The next apply takes the configured password over and calls no endpoint.
	before := len(f.requests)
	plan := userPlan(map[string]any{"id": 1, "name": "Bot", "is_admin": true})
	state = h.mustUpdate(h.object(plan), state)
	eq(t, "requests of the update after an import", f.requestsSince(before), []string{})
	eq(t, "password after update", h.attr(state, "password"), userPassword)

	// An id that is not in the list is gone.
	gone, errs := h.read(h.object(map[string]any{"id": 77}))
	if errs != "" || !gone.IsNull() {
		t.Errorf("read of an unknown id = %v, %q; want the resource removed", gone, errs)
	}
}

// Without a Pro licence Vikunja answers 404 for every /admin route. That must
// be reported as such, and never read as "the user is gone".
func TestUserWithoutProLicence(t *testing.T) {
	f, c := newFakeAPI(t)
	h := newHarness(t, NewUserResource(), c)
	state := h.mustCreate(h.object(userPlan(nil)))
	f.noLicence = true

	_, errs := h.create(h.object(userPlan(map[string]any{"username": "other"})))
	if !strings.Contains(errs, "Creating user failed") || !strings.Contains(errs, "Vikunja Pro licence") || !strings.Contains(errs, "HTTP 404") {
		t.Errorf("create error = %q", errs)
	}
	got, errs := h.read(state)
	if !strings.Contains(errs, "Vikunja Pro licence") {
		t.Errorf("read error = %q", errs)
	}
	if got.IsNull() {
		t.Error("read removed the resource from the state on a 404 of the list")
	}
	plan := userPlan(map[string]any{"id": 1, "is_admin": true})
	if _, errs := h.update(h.object(plan), state); !strings.Contains(errs, "Vikunja Pro licence") {
		t.Errorf("update error = %q", errs)
	}
}

// A message that repeats the password and a JWT must not reach a diagnostic.
func TestUserErrorsLeakNoSecrets(t *testing.T) {
	f, c := newFakeAPI(t)
	f.echoSecrets = true
	h := newHarness(t, NewUserResource(), c)
	_, errs := h.create(h.object(userPlan(nil)))
	if !strings.Contains(errs, "Creating user failed") || !strings.Contains(errs, "HTTP 400") {
		t.Fatalf("create error = %q", errs)
	}
	for _, secret := range []string{userPassword, testJWT, "eyJ"} {
		if strings.Contains(errs, secret) {
			t.Errorf("the diagnostic contains %q: %s", secret, errs)
		}
	}
}
