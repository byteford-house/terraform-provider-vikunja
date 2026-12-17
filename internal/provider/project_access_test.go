package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/defaults"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/byteford-house/terraform-provider-vikunja/internal/client"
)

// The tests in this file drive vikunja_project_user_share and
// vikunja_project_team_share against a small stateful fake of the Vikunja
// routes they use, and keep the README's token permission sets honest. They
// need neither Docker nor a Terraform CLI; project_access_acc_test.go is the
// real check.

// fakeShares is project 1 (owned by "admin", the user the provider logs in
// as) with the users and teams it is shared with. It mimics what Vikunja
// v2.8.0 does and the provider has to cope with:
//   - sharing with the owner, or twice, answers 409,
//   - a user or team that does not exist answers 404,
//   - the lists show two entries per page,
//   - deleting a share that is not there answers 403, not 404,
//   - the user routes take the user NAME in the last path segment.
type fakeShares struct {
	mu          sync.Mutex
	users       []string // in the order they were shared with
	userPerm    map[string]int
	teams       []int
	teamPerm    map[int]int
	lastBody    map[string]any
	forbidWrite bool // DELETE answers 403 and keeps the share, like a caller that is no admin
	mux         *http.ServeMux
}

var (
	knownUsers = map[string]bool{"admin": true, "alice": true, "bob": true, "carol": true, "dave": true, "erin": true, "al ice": true}
	knownTeams = map[int]bool{5: true, 6: true, 7: true}
)

func newShareFake() *fakeShares {
	f := &fakeShares{userPerm: map[string]int{}, teamPerm: map[int]int{}, mux: http.NewServeMux()}
	const v1 = "/api/v1"
	projectGone := func(w http.ResponseWriter, r *http.Request) bool {
		if r.PathValue("p") != "1" {
			writeErr(w, http.StatusNotFound, "This project does not exist.")
			return true
		}
		return false
	}
	body := func(r *http.Request) map[string]any {
		m := map[string]any{}
		_ = json.NewDecoder(r.Body).Decode(&m)
		f.lastBody = m
		return m
	}
	perm := func(w http.ResponseWriter, in map[string]any) (int, bool) {
		v, ok := in["permission"].(float64)
		if !ok {
			return 0, true // Vikunja's default
		}
		if v < 0 || v > 2 {
			writeErr(w, http.StatusBadRequest, "Invalid permission.")
			return 0, false
		}
		return int(v), true
	}
	page := func(w http.ResponseWriter, r *http.Request, n int) (from, to int) {
		p, _ := strconv.Atoi(r.URL.Query().Get("page"))
		from, to = min((p-1)*2, n), min(p*2, n)
		w.Header().Set("x-pagination-total-pages", strconv.Itoa(max((n+1)/2, 1)))
		return from, to
	}

	f.mux.HandleFunc("PUT "+v1+"/projects/{p}/users", func(w http.ResponseWriter, r *http.Request) {
		if projectGone(w, r) {
			return
		}
		in := body(r)
		name, _ := in["username"].(string)
		p, ok := perm(w, in)
		switch {
		case !ok:
		case !knownUsers[name]:
			writeErr(w, http.StatusNotFound, "The user does not exist.")
		case name == "admin":
			writeErr(w, http.StatusConflict, "This user already has access to this project.")
		case f.hasUser(name):
			writeErr(w, http.StatusConflict, "This user already has access to this project.")
		default:
			f.users = append(f.users, name)
			f.userPerm[name] = p
			writeJSON(w, http.StatusCreated, map[string]any{"id": len(f.users), "username": name, "permission": p})
		}
	})
	f.mux.HandleFunc("GET "+v1+"/projects/{p}/users", func(w http.ResponseWriter, r *http.Request) {
		if projectGone(w, r) {
			return
		}
		from, to := page(w, r, len(f.users))
		out := []map[string]any{}
		for i, name := range f.users[from:to] {
			out = append(out, map[string]any{"id": from + i + 100, "username": name, "permission": f.userPerm[name]})
		}
		writeJSON(w, http.StatusOK, out)
	})
	f.mux.HandleFunc("POST "+v1+"/projects/{p}/users/{u}", func(w http.ResponseWriter, r *http.Request) {
		if projectGone(w, r) {
			return
		}
		name := r.PathValue("u")
		in := body(r)
		p, ok := perm(w, in)
		switch {
		case !ok:
		case !f.hasUser(name):
			writeErr(w, http.StatusNotFound, "The user does not exist.")
		default:
			f.userPerm[name] = p
			writeJSON(w, http.StatusOK, map[string]any{"username": name, "permission": p})
		}
	})
	f.mux.HandleFunc("DELETE "+v1+"/projects/{p}/users/{u}", func(w http.ResponseWriter, r *http.Request) {
		if projectGone(w, r) {
			return
		}
		name := r.PathValue("u")
		if f.forbidWrite || !f.hasUser(name) {
			writeErr(w, http.StatusForbidden, "This user does not have access to the project.")
			return
		}
		kept := f.users[:0]
		for _, u := range f.users {
			if u != name {
				kept = append(kept, u)
			}
		}
		f.users = kept
		delete(f.userPerm, name)
		writeJSON(w, http.StatusOK, map[string]string{"message": "The user was successfully removed from the project."})
	})

	f.mux.HandleFunc("PUT "+v1+"/projects/{p}/teams", func(w http.ResponseWriter, r *http.Request) {
		if projectGone(w, r) {
			return
		}
		in := body(r)
		id := int(floatOf(in["team_id"]))
		p, ok := perm(w, in)
		switch {
		case !ok:
		case !knownTeams[id]:
			writeErr(w, http.StatusNotFound, "The team does not exist.")
		case f.hasTeam(id):
			writeErr(w, http.StatusConflict, "This team already has access.")
		default:
			f.teams = append(f.teams, id)
			f.teamPerm[id] = p
			writeJSON(w, http.StatusCreated, map[string]any{"id": len(f.teams), "team_id": id, "permission": p})
		}
	})
	f.mux.HandleFunc("GET "+v1+"/projects/{p}/teams", func(w http.ResponseWriter, r *http.Request) {
		if projectGone(w, r) {
			return
		}
		from, to := page(w, r, len(f.teams))
		out := []map[string]any{}
		for _, id := range f.teams[from:to] {
			out = append(out, map[string]any{"id": id, "name": fmt.Sprintf("team %d", id), "permission": f.teamPerm[id]})
		}
		writeJSON(w, http.StatusOK, out)
	})
	f.mux.HandleFunc("POST "+v1+"/projects/{p}/teams/{t}", func(w http.ResponseWriter, r *http.Request) {
		if projectGone(w, r) {
			return
		}
		id, _ := strconv.Atoi(r.PathValue("t"))
		in := body(r)
		p, ok := perm(w, in)
		switch {
		case !ok:
		case !f.hasTeam(id):
			writeErr(w, http.StatusNotFound, "The team does not exist.")
		default:
			f.teamPerm[id] = p
			writeJSON(w, http.StatusOK, map[string]any{"team_id": id, "permission": p})
		}
	})
	f.mux.HandleFunc("DELETE "+v1+"/projects/{p}/teams/{t}", func(w http.ResponseWriter, r *http.Request) {
		if projectGone(w, r) {
			return
		}
		id, _ := strconv.Atoi(r.PathValue("t"))
		if f.forbidWrite || !f.hasTeam(id) {
			writeErr(w, http.StatusForbidden, "This team does not have access to the project.")
			return
		}
		kept := f.teams[:0]
		for _, t := range f.teams {
			if t != id {
				kept = append(kept, t)
			}
		}
		f.teams = kept
		delete(f.teamPerm, id)
		writeJSON(w, http.StatusOK, map[string]string{"message": "The team was successfully deleted."})
	})
	return f
}

func floatOf(v any) float64 { f, _ := v.(float64); return f }

func (f *fakeShares) hasUser(name string) bool {
	for _, u := range f.users {
		if u == name {
			return true
		}
	}
	return false
}

func (f *fakeShares) hasTeam(id int) bool {
	for _, t := range f.teams {
		if t == id {
			return true
		}
	}
	return false
}

// handler serves the routes one request at a time.
func (f *fakeShares) handler(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.mux.ServeHTTP(w, r)
}

// client returns a client that is logged in to the fake as "admin".
func (f *fakeShares) client(t *testing.T) *client.ClientWithResponses {
	t.Helper()
	srv := fakeVikunja(t, f.handler)
	resp := configure(t, sp(srv.URL), sp("admin"), sp(testPassword))
	if resp.Diagnostics.HasError() {
		t.Fatal(diagText(resp))
	}
	return resp.ResourceData.(*client.ClientWithResponses)
}

func userShare(permission int) map[string]any {
	return map[string]any{"project_id": 1, "username": "alice", "permission": permission}
}

func TestProjectUserShareLifecycle(t *testing.T) {
	f := newShareFake()
	c := f.client(t)
	h := newHarness(t, NewProjectUserShareResource(), c)

	st := h.mustCreate(h.object(userShare(0)))
	eq(t, "id", h.attr(st, "id"), "1/alice")
	eq(t, "project_id", h.attr(st, "project_id"), 1)
	eq(t, "username", h.attr(st, "username"), "alice")
	eq(t, "permission", h.attr(st, "permission"), 0)
	eq(t, "permission sent", f.lastBody["permission"], float64(0)) // 0 is sent, not left out
	eq(t, "username sent", f.lastBody["username"], "alice")

	// Read sees what the server has, and what changed behind Terraform's back.
	f.userPerm["alice"] = 1
	st = h.mustRead(st)
	eq(t, "permission after a change in Vikunja", h.attr(st, "permission"), 1)

	// Update changes the permission in place, through the user's NAME.
	plan := h.object(map[string]any{"id": "1/alice", "project_id": 1, "username": "alice", "permission": 2})
	st = h.mustUpdate(plan, st)
	eq(t, "permission after update", h.attr(st, "permission"), 2)
	eq(t, "server permission", f.userPerm["alice"], 2)
	eq(t, "id after update", h.attr(st, "id"), "1/alice")

	// Import takes <project_id>/<username>; a read then fills the rest.
	imported, errs := h.importState("1/alice")
	if errs != "" {
		t.Fatalf("import: %s", errs)
	}
	imported = h.mustRead(imported)
	eq(t, "imported permission", h.attr(imported, "permission"), 2)
	eq(t, "imported id", h.attr(imported, "id"), "1/alice")

	h.mustDelete(st)
	if f.hasUser("alice") {
		t.Error("alice still has access after delete")
	}
	// Reading a share that is gone removes it from the state.
	gone, errs := h.read(st)
	if errs != "" || !gone.IsNull() {
		t.Errorf("read after delete: diagnostics %q, gone: %v", errs, gone.IsNull())
	}
	// Deleting it again is not an error: Vikunja's 403 is settled by the list.
	h.mustDelete(st)
}

func TestProjectTeamShareLifecycle(t *testing.T) {
	f := newShareFake()
	h := newHarness(t, NewProjectTeamShareResource(), f.client(t))

	st := h.mustCreate(h.object(map[string]any{"project_id": 1, "team_id": 5, "permission": 1}))
	eq(t, "id", h.attr(st, "id"), "1/5")
	eq(t, "team_id", h.attr(st, "team_id"), 5)
	eq(t, "permission", h.attr(st, "permission"), 1)
	eq(t, "team id sent", f.lastBody["team_id"], float64(5))

	f.teamPerm[5] = 0
	st = h.mustRead(st)
	eq(t, "permission after a change in Vikunja", h.attr(st, "permission"), 0)

	plan := h.object(map[string]any{"id": "1/5", "project_id": 1, "team_id": 5, "permission": 2})
	st = h.mustUpdate(plan, st)
	eq(t, "permission after update", h.attr(st, "permission"), 2)
	eq(t, "server permission", f.teamPerm[5], 2)

	imported, errs := h.importState("1/5")
	if errs != "" {
		t.Fatalf("import: %s", errs)
	}
	imported = h.mustRead(imported)
	eq(t, "imported id", h.attr(imported, "id"), "1/5")
	eq(t, "imported permission", h.attr(imported, "permission"), 2)

	h.mustDelete(st)
	if f.hasTeam(5) {
		t.Error("team 5 still has access after delete")
	}
	gone, errs := h.read(st)
	if errs != "" || !gone.IsNull() {
		t.Errorf("read after delete: diagnostics %q, gone: %v", errs, gone.IsNull())
	}
	h.mustDelete(st)
}

// Sharing with the project's owner, with a user that does not exist, or twice
// fails with what Vikunja says, and nothing secret is in the message.
func TestProjectUserShareShowsVikunjasError(t *testing.T) {
	f := newShareFake()
	h := newHarness(t, NewProjectUserShareResource(), f.client(t))

	for _, tc := range []struct {
		name, user, want string
	}{
		{"owner", "admin", "HTTP 409: This user already has access to this project."},
		{"unknown user", "nobody", "HTTP 404: The user does not exist."},
	} {
		_, errs := h.create(h.object(map[string]any{"project_id": 1, "username": tc.user, "permission": 0}))
		if !strings.Contains(errs, tc.want) {
			t.Errorf("sharing with the %s: %q, want it to contain %q", tc.name, errs, tc.want)
		}
		for _, secret := range []string{testPassword, testJWT} {
			if strings.Contains(errs, secret) {
				t.Errorf("sharing with the %s: the message contains a secret", tc.name)
			}
		}
	}
	h.mustCreate(h.object(userShare(0)))
	if _, errs := h.create(h.object(userShare(0))); !strings.Contains(errs, "409") {
		t.Errorf("sharing twice: %q, want a 409", errs)
	}
	if _, errs := h.create(h.object(map[string]any{"project_id": 2, "username": "alice", "permission": 0})); !strings.Contains(errs, "This project does not exist.") {
		t.Errorf("sharing a project that does not exist: %q", errs)
	}
	if len(f.users) != 1 {
		t.Errorf("the failed shares left %v behind", f.users)
	}
}

func TestProjectTeamShareShowsVikunjasError(t *testing.T) {
	f := newShareFake()
	h := newHarness(t, NewProjectTeamShareResource(), f.client(t))

	if _, errs := h.create(h.object(map[string]any{"project_id": 1, "team_id": 99, "permission": 0})); !strings.Contains(errs, "HTTP 404: The team does not exist.") {
		t.Errorf("unknown team: %q", errs)
	}
	h.mustCreate(h.object(map[string]any{"project_id": 1, "team_id": 5, "permission": 0}))
	if _, errs := h.create(h.object(map[string]any{"project_id": 1, "team_id": 5, "permission": 0})); !strings.Contains(errs, "HTTP 409: This team already has access.") {
		t.Errorf("sharing twice: %q", errs)
	}
}

// A share on the last page of the list is found, a project that is gone makes
// the share go from the state, and a user name is found in any case.
func TestProjectSharesAreFoundInTheList(t *testing.T) {
	f := newShareFake()
	c := f.client(t)
	uh := newHarness(t, NewProjectUserShareResource(), c)
	for _, name := range []string{"alice", "bob", "carol", "dave", "erin"} { // 3 pages of 2
		uh.mustCreate(uh.object(map[string]any{"project_id": 1, "username": name, "permission": 0}))
	}
	f.userPerm["erin"] = 2
	st := uh.mustRead(uh.object(map[string]any{"id": "1/erin", "project_id": 1, "username": "erin", "permission": 0}))
	eq(t, "permission of the user on page 3", uh.attr(st, "permission"), 2)

	// Another spelling of the name is the same user; the configured one stays.
	st = uh.mustRead(uh.object(map[string]any{"id": "1/Erin", "project_id": 1, "username": "Erin", "permission": 2}))
	eq(t, "username keeps its spelling", uh.attr(st, "username"), "Erin")
	eq(t, "id keeps its spelling", uh.attr(st, "id"), "1/Erin")

	gone, errs := uh.read(uh.object(map[string]any{"id": "2/erin", "project_id": 2, "username": "erin", "permission": 0}))
	if errs != "" || !gone.IsNull() {
		t.Errorf("read in a project that does not exist: diagnostics %q, gone: %v", errs, gone.IsNull())
	}

	th := newHarness(t, NewProjectTeamShareResource(), c)
	for _, id := range []int{5, 6, 7} {
		th.mustCreate(th.object(map[string]any{"project_id": 1, "team_id": id, "permission": 0}))
	}
	f.teamPerm[7] = 1
	tst := th.mustRead(th.object(map[string]any{"id": "1/7", "project_id": 1, "team_id": 7, "permission": 0}))
	eq(t, "permission of the team on page 2", th.attr(tst, "permission"), 1)
	gone, errs = th.read(th.object(map[string]any{"id": "1/8", "project_id": 1, "team_id": 8, "permission": 0}))
	if errs != "" || !gone.IsNull() {
		t.Errorf("read of a team that is not shared with: diagnostics %q, gone: %v", errs, gone.IsNull())
	}
}

// The user name goes into the URL path, so it is escaped.
func TestProjectUserShareEscapesTheUsername(t *testing.T) {
	f := newShareFake()
	h := newHarness(t, NewProjectUserShareResource(), f.client(t))
	plan := map[string]any{"project_id": 1, "username": "al ice", "permission": 0}
	st := h.mustCreate(h.object(plan))
	plan["permission"], plan["id"] = 1, "1/al ice"
	st = h.mustUpdate(h.object(plan), st)
	eq(t, "permission", f.userPerm["al ice"], 1)
	h.mustDelete(st)
	if f.hasUser("al ice") {
		t.Error("the share was not deleted")
	}
}

// A 403 on delete that is not "the share is gone" stays an error, and the
// share stays in the state.
func TestProjectSharesDeleteForbiddenIsAnError(t *testing.T) {
	f := newShareFake()
	c := f.client(t)
	uh, th := newHarness(t, NewProjectUserShareResource(), c), newHarness(t, NewProjectTeamShareResource(), c)
	ust := uh.mustCreate(uh.object(userShare(0)))
	tst := th.mustCreate(th.object(map[string]any{"project_id": 1, "team_id": 5, "permission": 0}))

	f.forbidWrite = true
	if errs := uh.delete(ust); !strings.Contains(errs, "HTTP 403") {
		t.Errorf("deleting a user share without the right to: %q, want a 403", errs)
	}
	if errs := th.delete(tst); !strings.Contains(errs, "HTTP 403") {
		t.Errorf("deleting a team share without the right to: %q, want a 403", errs)
	}
	if !f.hasUser("alice") || !f.hasTeam(5) {
		t.Error("the shares are gone")
	}
}

// A project that is gone takes its shares with it: Vikunja answers 404 for
// the delete, which is what Delete wants.
func TestProjectSharesDeleteInAGoneProjectIsNotAnError(t *testing.T) {
	f := newShareFake()
	c := f.client(t)
	uh, th := newHarness(t, NewProjectUserShareResource(), c), newHarness(t, NewProjectTeamShareResource(), c)
	if errs := uh.delete(uh.object(map[string]any{"id": "2/alice", "project_id": 2, "username": "alice", "permission": 0})); errs != "" {
		t.Errorf("deleting a user share of a project that does not exist: %q", errs)
	}
	if errs := th.delete(th.object(map[string]any{"id": "2/5", "project_id": 2, "team_id": 5, "permission": 0})); errs != "" {
		t.Errorf("deleting a team share of a project that does not exist: %q", errs)
	}
}

func TestProjectShareImportRejectsBadIDs(t *testing.T) {
	f := newShareFake()
	c := f.client(t)
	uh, th := newHarness(t, NewProjectUserShareResource(), c), newHarness(t, NewProjectTeamShareResource(), c)
	for _, id := range []string{"", "1", "alice", "x/alice", "0/alice", "1/"} {
		if _, errs := uh.importState(id); !strings.Contains(errs, "Invalid import id") {
			t.Errorf("user share import %q: %q, want an error", id, errs)
		}
	}
	for _, id := range []string{"", "1", "1/alice", "x/5", "0/5", "1/0", "1/-5"} {
		if _, errs := th.importState(id); !strings.Contains(errs, "Invalid import id") {
			t.Errorf("team share import %q: %q, want an error", id, errs)
		}
	}
}

// The permission is 0 (read only) unless set, and only 0 to 2 are valid.
func TestProjectSharePermissionDefaultAndRange(t *testing.T) {
	ctx := context.Background()
	for _, r := range []resource.Resource{NewProjectUserShareResource(), NewProjectTeamShareResource()} {
		var s resource.SchemaResponse
		r.Schema(ctx, resource.SchemaRequest{}, &s)
		a := s.Schema.Attributes["permission"].(schema.Int64Attribute)
		if !a.Optional || !a.Computed || a.Default == nil || len(a.Validators) != 1 {
			t.Fatalf("permission: optional %v, computed %v, default %v, validators %d", a.Optional, a.Computed, a.Default, len(a.Validators))
		}
		var d defaults.Int64Response
		a.Default.DefaultInt64(ctx, defaults.Int64Request{}, &d)
		eq(t, "default permission", d.PlanValue.ValueInt64(), 0)
		for v, ok := range map[int64]bool{-1: false, 0: true, 1: true, 2: true, 3: false} {
			var vr validator.Int64Response
			a.Validators[0].ValidateInt64(ctx, validator.Int64Request{ConfigValue: types.Int64Value(v)}, &vr)
			if vr.Diagnostics.HasError() == ok {
				t.Errorf("permission %d: valid = %v, want %v", v, !vr.Diagnostics.HasError(), ok)
			}
		}
		if len(a.PlanModifiers) != 0 {
			t.Error("the permission must change in place: no RequiresReplace")
		}
	}
}

// ---- API token permissions ----

// The route-group permissions an API token needs for the two share
// resources, on top of nothing else: they call only these routes. Like
// token_permissions_test.go this table is the single source: the README and
// docs/index.md list it, the unit test below runs the resources against a
// server that enforces it, and the acceptance test creates its token from it
// and checks the keys against GET /routes of the real Vikunja.
const (
	pProjectUsers = pProject + "/:project/users"
	pProjectTeams = pProject + "/:project/teams"
)

var shareReadRoutes = []routePermission{
	{"projects_users", "read_all", http.MethodGet, pProjectUsers},
	{"projects_teams", "read_all", http.MethodGet, pProjectTeams},
}

var shareWriteRoutes = append(append([]routePermission(nil), shareReadRoutes...),
	routePermission{"projects_users", "create", http.MethodPut, pProjectUsers},
	routePermission{"projects_users", "update", http.MethodPost, pProjectUsers + "/:user"},
	routePermission{"projects_users", "delete", http.MethodDelete, pProjectUsers + "/:user"},
	routePermission{"projects_teams", "create", http.MethodPut, pProjectTeams},
	routePermission{"projects_teams", "update", http.MethodPost, pProjectTeams + "/:team"},
	routePermission{"projects_teams", "delete", http.MethodDelete, pProjectTeams + "/:team"},
)

func TestDocsListTheShareTokenPermissions(t *testing.T) {
	for _, file := range []string{"../../README.md", "../../docs/index.md"} {
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		doc := string(raw)
		for name, routes := range map[string][]routePermission{"read-only": shareReadRoutes, "read and write": shareWriteRoutes} {
			if !strings.Contains(doc, permissionsHCL(routes)) {
				t.Errorf("%s does not contain the share %s permission set verbatim:\n%s", file, name, permissionsHCL(routes))
			}
		}
	}
}

var shareRouteTemplates = []struct {
	re  *regexp.Regexp
	rep string
}{
	{regexp.MustCompile(`^/api/v1/projects/\d+/users/[^/]+$`), pProjectUsers + "/:user"},
	{regexp.MustCompile(`^/api/v1/projects/\d+/users$`), pProjectUsers},
	{regexp.MustCompile(`^/api/v1/projects/\d+/teams/\d+$`), pProjectTeams + "/:team"},
	{regexp.MustCompile(`^/api/v1/projects/\d+/teams$`), pProjectTeams},
}

func shareRouteKey(r *http.Request) string {
	for _, rt := range shareRouteTemplates {
		if rt.re.MatchString(r.URL.Path) {
			return r.Method + " " + rt.rep
		}
	}
	return r.Method + " " + r.URL.Path
}

// tokenClient returns a client that authenticates with an API token whose
// permissions are exactly routes: any other route is answered with 401, as
// Vikunja does. used collects the routes that were allowed and called.
func (f *fakeShares) tokenClient(t *testing.T, routes []routePermission) (*client.ClientWithResponses, func() []string) {
	t.Helper()
	noAmbientCredentials(t)
	allowed := map[string]bool{}
	for _, r := range routes {
		allowed[r.Method+" "+r.Path] = true
	}
	var mu sync.Mutex
	used := map[string]bool{}
	srv := newRecordingVikunja(t, func(w http.ResponseWriter, r *http.Request) {
		key := shareRouteKey(r)
		mu.Lock()
		if allowed[key] {
			used[key] = true
		}
		mu.Unlock()
		if !allowed[key] {
			writeErr(w, http.StatusUnauthorized, "Unauthorized")
			return
		}
		f.handler(w, r)
	})
	resp := configureWithToken(t, ptr(srv.URL), nil, nil, ptr(testAPIToken))
	if resp.Diagnostics.HasError() {
		t.Fatal(diagText(resp))
	}
	return resp.ResourceData.(*client.ClientWithResponses), func() []string {
		mu.Lock()
		defer mu.Unlock()
		var out []string
		for k := range used {
			out = append(out, k)
		}
		sort.Strings(out)
		return out
	}
}

// The read-only set is enough to plan (refresh) both resources, uses no more
// than it has, and cannot write.
func TestShareTokenReadOnlySetIsEnoughToRefresh(t *testing.T) {
	f := newShareFake()
	f.users, f.userPerm = []string{"alice"}, map[string]int{"alice": 1}
	f.teams, f.teamPerm = []int{5}, map[int]int{5: 2}
	c, used := f.tokenClient(t, shareReadRoutes)
	uh, th := newHarness(t, NewProjectUserShareResource(), c), newHarness(t, NewProjectTeamShareResource(), c)

	ust := uh.mustRead(uh.object(map[string]any{"id": "1/alice", "project_id": 1, "username": "alice", "permission": 1}))
	tst := th.mustRead(th.object(map[string]any{"id": "1/5", "project_id": 1, "team_id": 5, "permission": 2}))
	if got, want := strings.Join(used(), "\n"), strings.Join(routeKeys(shareReadRoutes), "\n"); got != want {
		t.Errorf("refresh used these routes:\n%s\nthe read-only set is:\n%s", got, want)
	}

	for what, errs := range map[string]string{
		"create user": func() string { _, e := uh.create(uh.object(userShare(0))); return e }(),
		"update user": func() string { _, e := uh.update(uh.object(userShare(2)), ust); return e }(),
		"delete user": uh.delete(ust),
		"create team": func() string {
			_, e := th.create(th.object(map[string]any{"project_id": 1, "team_id": 6, "permission": 0}))
			return e
		}(),
		"update team": func() string {
			_, e := th.update(th.object(map[string]any{"id": "1/5", "project_id": 1, "team_id": 5, "permission": 0}), tst)
			return e
		}(),
		"delete team": th.delete(tst),
	} {
		if !strings.Contains(errs, "HTTP 401") {
			t.Errorf("%s with the read-only set: %q, want a 401", what, errs)
		}
	}
}

// The read and write set is enough to apply both resources, and exactly what
// it takes: every route in it is used.
func TestShareTokenWriteSetIsEnoughToApply(t *testing.T) {
	f := newShareFake()
	c, used := f.tokenClient(t, shareWriteRoutes)
	uh, th := newHarness(t, NewProjectUserShareResource(), c), newHarness(t, NewProjectTeamShareResource(), c)

	ust := uh.mustCreate(uh.object(userShare(0)))
	ust = uh.mustRead(ust)
	ust = uh.mustUpdate(uh.object(map[string]any{"id": "1/alice", "project_id": 1, "username": "alice", "permission": 1}), ust)
	uh.mustDelete(ust)

	tst := th.mustCreate(th.object(map[string]any{"project_id": 1, "team_id": 5, "permission": 0}))
	tst = th.mustRead(tst)
	tst = th.mustUpdate(th.object(map[string]any{"id": "1/5", "project_id": 1, "team_id": 5, "permission": 1}), tst)
	th.mustDelete(tst)

	if got, want := strings.Join(used(), "\n"), strings.Join(routeKeys(shareWriteRoutes), "\n"); got != want {
		t.Errorf("apply used these routes:\n%s\nthe read and write set is:\n%s", got, want)
	}
}

func TestShareTokenPermissionSetsAreConsistent(t *testing.T) {
	seen := map[string]bool{}
	for _, r := range shareWriteRoutes {
		if key := r.Group + "." + r.Permission; seen[key] {
			t.Errorf("%s is listed twice", key)
		} else {
			seen[key] = true
		}
	}
	for _, r := range shareReadRoutes {
		if r.Method != http.MethodGet {
			t.Errorf("the read-only set has %s %s", r.Method, r.Path)
		}
	}
}
