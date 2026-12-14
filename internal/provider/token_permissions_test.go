package provider

import (
	"fmt"
	"net/http"
	"os"
	"regexp"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/resource"

	"github.com/byteford-house/terraform-provider-vikunja/internal/client"
)

// The route-group permissions an API token needs for the project, label,
// project view and kanban bucket resources. This table is the single source:
// the README and docs/index.md list it (TestDocsListTheTokenPermissions keeps them equal),
// the unit test below runs the resources against a server that enforces it,
// and the acceptance test creates its tokens from it and checks the keys
// against GET /routes of the real Vikunja.
//
// Group and Permission are the keys of GET /api/v1/routes. Method and Path
// are the route behind the key (Vikunja's own path syntax), which is how the
// tests tie a key to the request the provider sends.
type routePermission struct{ Group, Permission, Method, Path string }

const (
	pProject = "/api/v1/projects"
	pView    = pProject + "/:project/views"
	pBucket  = pView + "/:view/buckets"
	pLabel   = "/api/v1/labels"
)

// tokenReadRoutes is enough for terraform plan and refresh of the four
// resources. labels.read_all is there because Vikunja answers 403 for a label
// that no longer exists, and the provider settles that by listing the labels.
var tokenReadRoutes = []routePermission{
	{"projects", "read_one", http.MethodGet, pProject + "/:project"},
	{"projects_views", "read_one", http.MethodGet, pView + "/:view"},
	{"projects", "views_buckets", http.MethodGet, pBucket},
	{"labels", "read_one", http.MethodGet, pLabel + "/:label"},
	{"labels", "read_all", http.MethodGet, pLabel},
}

// tokenWriteRoutes is the read set plus create, update and delete: terraform
// apply.
var tokenWriteRoutes = append(append([]routePermission(nil), tokenReadRoutes...),
	routePermission{"projects", "create", http.MethodPut, pProject},
	routePermission{"projects", "update", http.MethodPost, pProject + "/:project"},
	routePermission{"projects", "delete", http.MethodDelete, pProject + "/:project"},
	routePermission{"projects_views", "create", http.MethodPut, pView},
	routePermission{"projects_views", "update", http.MethodPost, pView + "/:view"},
	routePermission{"projects_views", "delete", http.MethodDelete, pView + "/:view"},
	routePermission{"projects", "views_buckets_create", http.MethodPut, pBucket},
	routePermission{"projects", "views_buckets_update", http.MethodPost, pBucket + "/:bucket"},
	routePermission{"projects", "views_buckets_delete", http.MethodDelete, pBucket + "/:bucket"},
	routePermission{"labels", "create", http.MethodPut, pLabel},
	routePermission{"labels", "update", http.MethodPost, pLabel + "/:label"},
	routePermission{"labels", "delete", http.MethodDelete, pLabel + "/:label"},
)

// permissionMap groups the set the way a token's permissions are written.
func permissionMap(routes []routePermission) map[string][]string {
	m := map[string][]string{}
	for _, r := range routes {
		m[r.Group] = append(m[r.Group], r.Permission)
	}
	for _, perms := range m {
		sort.Strings(perms)
	}
	return m
}

// permissionsHCL renders the set as the `permissions` argument of
// vikunja_api_token, the form the README shows.
func permissionsHCL(routes []routePermission) string {
	m := permissionMap(routes)
	groups := make([]string, 0, len(m))
	width := 0
	for g := range m {
		groups = append(groups, g)
		width = max(width, len(g))
	}
	sort.Strings(groups)
	var b strings.Builder
	b.WriteString("permissions = {\n")
	for _, g := range groups {
		quoted := make([]string, len(m[g]))
		for i, p := range m[g] {
			quoted[i] = fmt.Sprintf("%q", p)
		}
		fmt.Fprintf(&b, "  %-*s = [%s]\n", width, g, strings.Join(quoted, ", "))
	}
	b.WriteString("}\n")
	return b.String()
}

func TestDocsListTheTokenPermissions(t *testing.T) {
	for _, file := range []string{"../../README.md", "../../docs/index.md"} {
		doc, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for name, routes := range map[string][]routePermission{"read-only": tokenReadRoutes, "read and write": tokenWriteRoutes} {
			if !strings.Contains(string(doc), permissionsHCL(routes)) {
				t.Errorf("%s does not contain the %s permission set verbatim:\n%s", file, name, permissionsHCL(routes))
			}
		}
	}
}

func TestTokenPermissionSetsAreConsistent(t *testing.T) {
	seen := map[string]bool{}
	for _, r := range tokenWriteRoutes {
		if key := r.Group + "." + r.Permission; seen[key] {
			t.Errorf("%s is listed twice", key)
		} else {
			seen[key] = true
		}
	}
	for _, r := range tokenReadRoutes {
		if r.Method != http.MethodGet {
			t.Errorf("the read-only set has %s %s", r.Method, r.Path)
		}
	}
}

// permissionServer fakes the routes the four resources use, and answers 401
// like Vikunja does for a route that the token's permissions do not cover.
type permissionServer struct {
	*recordingVikunja
	usedMu  sync.Mutex
	allowed map[string]bool // "METHOD template"
	used    map[string]bool // routes that were allowed and used
}

var routeTemplates = []struct {
	re  *regexp.Regexp
	rep string
}{
	{regexp.MustCompile(`/projects/\d+`), "/projects/:project"},
	{regexp.MustCompile(`/views/\d+`), "/views/:view"},
	{regexp.MustCompile(`/buckets/\d+`), "/buckets/:bucket"},
	{regexp.MustCompile(`/labels/\d+`), "/labels/:label"},
}

func routeKey(method, path string) string {
	for _, rt := range routeTemplates {
		path = rt.re.ReplaceAllString(path, rt.rep)
	}
	return method + " " + path
}

func newPermissionServer(t *testing.T, routes []routePermission) *permissionServer {
	t.Helper()
	ps := &permissionServer{allowed: map[string]bool{}, used: map[string]bool{}}
	for _, r := range routes {
		ps.allowed[r.Method+" "+r.Path] = true
	}
	ps.recordingVikunja = newRecordingVikunja(t, func(w http.ResponseWriter, r *http.Request) {
		key := routeKey(r.Method, r.URL.Path)
		ps.usedMu.Lock()
		ok := ps.allowed[key]
		if ok {
			ps.used[key] = true
		}
		ps.usedMu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if !ok {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"message": "Unauthorized"}`))
			return
		}
		switch {
		case key == "PUT "+pProject, key == "GET "+pProject+"/:project", key == "POST "+pProject+"/:project":
			ps.reply(w, key, `{"id": 7, "title": "p"}`)
		case key == "PUT "+pView, key == "GET "+pView+"/:view", key == "POST "+pView+"/:view":
			ps.reply(w, key, `{"id": 21, "title": "v", "view_kind": "list"}`)
		case key == "GET "+pBucket:
			_, _ = w.Write([]byte(`[{"id": 40, "title": "b"}]`))
		case key == "PUT "+pBucket, key == "POST "+pBucket+"/:bucket":
			ps.reply(w, key, `{"id": 40, "title": "b"}`)
		case key == "GET "+pLabel:
			_, _ = w.Write([]byte(`[{"id": 3, "title": "l"}]`)) // label 9 is not in the list
		case key == "GET "+pLabel+"/:label" && r.URL.Path == "/api/v1/labels/9":
			w.WriteHeader(http.StatusForbidden) // what Vikunja 2.8.0 answers for a label that is gone
			_, _ = w.Write([]byte(`{"message": "You don't have the permission to see this"}`))
		case key == "PUT "+pLabel, key == "GET "+pLabel+"/:label", key == "POST "+pLabel+"/:label":
			ps.reply(w, key, `{"id": 3, "title": "l"}`)
		case r.Method == http.MethodDelete:
			_, _ = w.Write([]byte(`{"message": "ok"}`))
		default:
			w.WriteHeader(http.StatusInternalServerError)
		}
	})
	return ps
}

// reply answers 201 to a PUT (Vikunja's create) and 200 to everything else.
func (ps *permissionServer) reply(w http.ResponseWriter, key, body string) {
	if strings.HasPrefix(key, "PUT ") {
		w.WriteHeader(http.StatusCreated)
	}
	_, _ = w.Write([]byte(body))
}

func (ps *permissionServer) usedRoutes() []string {
	ps.usedMu.Lock()
	defer ps.usedMu.Unlock()
	var out []string
	for k := range ps.used {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func (ps *permissionServer) client(t *testing.T) *client.ClientWithResponses {
	t.Helper()
	noAmbientCredentials(t)
	resp := configureWithToken(t, ptr(ps.URL), nil, nil, ptr(testAPIToken))
	if resp.Diagnostics.HasError() {
		t.Fatal(diagText(resp))
	}
	return resp.ResourceData.(*client.ClientWithResponses)
}

// The four resources, as state (what terraform refresh reads) and as plans.
type tokenResource struct {
	name  string
	new   func() resource.Resource
	state map[string]any
	plan  map[string]any
	// updated is the plan of an update, create is the plan of a create.
	create map[string]any
}

func tokenResources() []tokenResource {
	return []tokenResource{
		{"project", NewProjectResource,
			map[string]any{"id": 7, "title": "p"},
			map[string]any{"id": 7, "title": "p2"},
			map[string]any{"title": "p"}},
		{"project view", NewProjectViewResource,
			map[string]any{"id": "7/21", "project_id": 7, "view_id": 21, "title": "v", "view_kind": "list"},
			map[string]any{"id": "7/21", "project_id": 7, "view_id": 21, "title": "v2", "view_kind": "list"},
			map[string]any{"project_id": 7, "title": "v", "view_kind": "list"}},
		{"kanban bucket", NewKanbanBucketResource,
			map[string]any{"id": "7/21/40", "project_id": 7, "view_id": 21, "bucket_id": 40, "title": "b"},
			map[string]any{"id": "7/21/40", "project_id": 7, "view_id": 21, "bucket_id": 40, "title": "b2"},
			map[string]any{"project_id": 7, "view_id": 21, "title": "b"}},
		{"label", NewLabelResource,
			map[string]any{"id": 3, "title": "l"},
			map[string]any{"id": 3, "title": "l2"},
			map[string]any{"title": "l"}},
	}
}

// refresh reads every resource, and a label that is gone, like terraform plan.
func refresh(t *testing.T, c *client.ClientWithResponses) {
	t.Helper()
	for _, tr := range tokenResources() {
		h := newHarness(t, tr.new(), c)
		state, diags := h.read(h.object(tr.state))
		if diags != "" || state.IsNull() {
			t.Errorf("refresh of the %s: diagnostics %q, state null: %v", tr.name, diags, state.IsNull())
		}
	}
	h := newHarness(t, NewLabelResource(), c)
	if state, diags := h.read(h.object(map[string]any{"id": 9, "title": "gone"})); diags != "" || !state.IsNull() {
		t.Errorf("refresh of a deleted label: diagnostics %q, gone: %v", diags, state.IsNull())
	}
}

// apply creates, updates and deletes every resource, like terraform apply.
func apply(t *testing.T, c *client.ClientWithResponses) {
	t.Helper()
	for _, tr := range tokenResources() {
		h := newHarness(t, tr.new(), c)
		if _, diags := h.create(h.object(tr.create)); diags != "" {
			t.Errorf("create of the %s: %s", tr.name, diags)
		}
		if _, diags := h.update(h.object(tr.plan), h.object(tr.state)); diags != "" {
			t.Errorf("update of the %s: %s", tr.name, diags)
		}
		if diags := h.delete(h.object(tr.state)); diags != "" {
			t.Errorf("delete of the %s: %s", tr.name, diags)
		}
	}
}

func routeKeys(routes []routePermission) []string {
	var out []string
	for _, r := range routes {
		out = append(out, r.Method+" "+r.Path)
	}
	sort.Strings(out)
	return out
}

// The read-only set is enough for terraform plan (refresh), and not more than
// needed: every route in it is used.
func TestTokenReadOnlySetIsEnoughToRefresh(t *testing.T) {
	ps := newPermissionServer(t, tokenReadRoutes)
	refresh(t, ps.client(t))
	if got, want := strings.Join(ps.usedRoutes(), "\n"), strings.Join(routeKeys(tokenReadRoutes), "\n"); got != want {
		t.Errorf("refresh used these routes:\n%s\nthe read-only set is:\n%s", got, want)
	}
}

// The read and write set is enough for terraform apply, and exactly what it
// takes: every route in it is used by a refresh, create, update or delete.
func TestTokenWriteSetIsEnoughToApply(t *testing.T) {
	ps := newPermissionServer(t, tokenWriteRoutes)
	c := ps.client(t)
	refresh(t, c)
	apply(t, c)
	if got, want := strings.Join(ps.usedRoutes(), "\n"), strings.Join(routeKeys(tokenWriteRoutes), "\n"); got != want {
		t.Errorf("refresh and apply used these routes:\n%s\nthe read and write set is:\n%s", got, want)
	}
}

// With the read-only set a write is refused with 401, and the diagnostic says so.
func TestTokenReadOnlySetCannotWrite(t *testing.T) {
	ps := newPermissionServer(t, tokenReadRoutes)
	c := ps.client(t)
	for _, tr := range tokenResources() {
		h := newHarness(t, tr.new(), c)
		if _, diags := h.create(h.object(tr.create)); !strings.Contains(diags, "401") {
			t.Errorf("create of the %s with the read-only set: %q, want a 401", tr.name, diags)
		}
		if _, diags := h.update(h.object(tr.plan), h.object(tr.state)); !strings.Contains(diags, "401") {
			t.Errorf("update of the %s with the read-only set: %q, want a 401", tr.name, diags)
		}
		if diags := h.delete(h.object(tr.state)); !strings.Contains(diags, "401") {
			t.Errorf("delete of the %s with the read-only set: %q, want a 401", tr.name, diags)
		}
	}
}
