package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"math/big"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/byteford-house/terraform-provider-vikunja/internal/client"
)

// The tests in this file drive the resources' CRUD methods against a small
// stateful fake of the Vikunja endpoints they use. They need no Docker and no
// Terraform CLI; the acceptance tests (*_acc_test.go) are the real check.

// fakeAPI keeps the webhooks, teams and link shares of one fake instance. It
// mimics the behaviours the provider has to work around:
//   - webhooks are listed two per page and never return secrets,
//   - GET /teams/{id} answers 403 for a team that does not exist,
//   - adding a team member ignores the admin flag; the admin endpoint toggles
//     and takes the user NAME,
//   - link shares never return their password,
//   - the /admin/users routes list two users per page, never return a
//     password, and answer 404 without a Pro licence (noLicence).
type fakeAPI struct {
	mu       sync.Mutex
	webhooks map[int]map[string]any
	teams    map[int]*fakeTeam
	shares   map[int]map[string]any
	users    map[int]map[string]any
	nextID   int
	requests []string
	// forbidTeam makes GET /teams/{id} answer 403 for existing teams too.
	forbidTeam map[int]bool

	// noLicence makes every /admin route answer 404, as Vikunja does without a
	// Pro licence.
	noLicence bool
	// failStatus makes PATCH /admin/users/{id}/status answer 500.
	failStatus bool
	// echoSecrets makes a rejected POST /admin/users answer with a message
	// that repeats the password and a JWT, the worst case for a leak.
	echoSecrets bool
	// lastCreate is the body of the last POST /admin/users; lastDeleteMode
	// the mode query of the last DELETE /admin/users/{id}.
	lastCreate     map[string]any
	lastDeleteMode string
}

// adminUserID is the user the provider logs in as; it is listed by
// /admin/users after the users created in a test (the ids of those are small).
const adminUserID = 1000

type fakeTeam struct {
	ID          int
	Name        string
	Description string
	IsPublic    bool
	Members     []map[string]any
}

func (f *fakeAPI) next() int { f.nextID++; return f.nextID }

func (t *fakeTeam) json() map[string]any {
	return map[string]any{"id": t.ID, "name": t.Name, "description": t.Description, "is_public": t.IsPublic, "members": t.Members}
}

func (t *fakeTeam) member(name string) map[string]any {
	for _, m := range t.Members {
		if m["username"] == name {
			return m
		}
	}
	return nil
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"message": msg})
}

// newFakeAPI returns the fake and a client logged in to it. Project 1 exists.
func newFakeAPI(t *testing.T) (*fakeAPI, *client.ClientWithResponses) {
	t.Helper()
	f := &fakeAPI{webhooks: map[int]map[string]any{}, teams: map[int]*fakeTeam{}, shares: map[int]map[string]any{}, users: map[int]map[string]any{
		adminUserID: {"id": adminUserID, "username": "admin", "email": "admin@example.com", "name": "", "is_admin": true, "status": 0},
	}}
	mux := http.NewServeMux()
	const v1 = "/api/v1"
	idOf := func(r *http.Request, name string) int { n, _ := strconv.Atoi(r.PathValue(name)); return n }
	body := func(r *http.Request) map[string]any {
		m := map[string]any{}
		_ = json.NewDecoder(r.Body).Decode(&m)
		return m
	}

	// Webhooks of project 1.
	mux.HandleFunc("GET "+v1+"/projects/{p}/webhooks", func(w http.ResponseWriter, r *http.Request) {
		if idOf(r, "p") != 1 {
			writeErr(w, 404, "This project does not exist.")
			return
		}
		page, _ := strconv.Atoi(r.URL.Query().Get("page"))
		var all []map[string]any
		for id := 1; id <= f.nextID; id++ {
			if wh, ok := f.webhooks[id]; ok {
				all = append(all, wh)
			}
		}
		from, to := (page-1)*2, page*2
		if from > len(all) {
			from = len(all)
		}
		if to > len(all) {
			to = len(all)
		}
		w.Header().Set("x-pagination-total-pages", strconv.Itoa((len(all)+1)/2))
		writeJSON(w, 200, all[from:to])
	})
	mux.HandleFunc("PUT "+v1+"/projects/{p}/webhooks", func(w http.ResponseWriter, r *http.Request) {
		if idOf(r, "p") != 1 {
			writeErr(w, 404, "This project does not exist.")
			return
		}
		in := body(r)
		wh := map[string]any{"id": f.next(), "project_id": idOf(r, "p"), "target_url": in["target_url"], "events": in["events"]}
		f.webhooks[wh["id"].(int)] = wh // the secret fields in `in` are dropped: write-only
		writeJSON(w, 201, wh)
	})
	mux.HandleFunc("POST "+v1+"/projects/{p}/webhooks/{w}", func(w http.ResponseWriter, r *http.Request) {
		in := body(r)
		wh, ok := f.webhooks[idOf(r, "w")]
		if !ok {
			writeErr(w, 404, "The webhook does not exist.")
			return
		}
		if in["target_url"] == nil || in["target_url"] == "" {
			writeErr(w, 400, "target_url is required")
			return
		}
		wh["events"] = in["events"]
		writeJSON(w, 200, wh)
	})
	mux.HandleFunc("DELETE "+v1+"/projects/{p}/webhooks/{w}", func(w http.ResponseWriter, r *http.Request) {
		if _, ok := f.webhooks[idOf(r, "w")]; !ok {
			writeErr(w, 404, "The webhook does not exist.")
			return
		}
		delete(f.webhooks, idOf(r, "w"))
		writeJSON(w, 200, map[string]string{"message": "ok"})
	})

	// Teams. The user the provider logs in as (id 1, "admin") is the creator.
	mux.HandleFunc("PUT "+v1+"/teams", func(w http.ResponseWriter, r *http.Request) {
		in := body(r)
		team := &fakeTeam{ID: f.next(), Name: fmt.Sprint(in["name"]), Members: []map[string]any{{"id": 1, "username": "admin", "admin": true}}}
		team.Description, _ = in["description"].(string)
		team.IsPublic, _ = in["is_public"].(bool)
		f.teams[team.ID] = team
		writeJSON(w, 201, team.json())
	})
	mux.HandleFunc("GET "+v1+"/teams", func(w http.ResponseWriter, r *http.Request) {
		all := []map[string]any{}
		for id := 1; id <= f.nextID; id++ {
			if team, ok := f.teams[id]; ok {
				all = append(all, team.json())
			}
		}
		w.Header().Set("x-pagination-total-pages", "1")
		writeJSON(w, 200, all)
	})
	mux.HandleFunc("GET "+v1+"/teams/{t}", func(w http.ResponseWriter, r *http.Request) {
		team, ok := f.teams[idOf(r, "t")]
		if !ok || f.forbidTeam[idOf(r, "t")] {
			writeErr(w, 403, "Forbidden")
			return
		}
		writeJSON(w, 200, team.json())
	})
	mux.HandleFunc("POST "+v1+"/teams/{t}", func(w http.ResponseWriter, r *http.Request) {
		team, ok := f.teams[idOf(r, "t")]
		if !ok {
			writeErr(w, 403, "Forbidden")
			return
		}
		in := body(r)
		team.Name = fmt.Sprint(in["name"])
		team.Description, _ = in["description"].(string)
		team.IsPublic, _ = in["is_public"].(bool)
		writeJSON(w, 200, team.json())
	})
	mux.HandleFunc("DELETE "+v1+"/teams/{t}", func(w http.ResponseWriter, r *http.Request) {
		if _, ok := f.teams[idOf(r, "t")]; !ok {
			writeErr(w, 404, "The team does not exist.")
			return
		}
		delete(f.teams, idOf(r, "t"))
		writeJSON(w, 200, map[string]string{"message": "ok"})
	})
	mux.HandleFunc("PUT "+v1+"/teams/{t}/members", func(w http.ResponseWriter, r *http.Request) {
		team, ok := f.teams[idOf(r, "t")]
		if !ok {
			writeErr(w, 404, "The team does not exist.")
			return
		}
		in := body(r)
		name := fmt.Sprint(in["username"])
		if team.member(name) != nil {
			writeErr(w, 400, "This user is already a member of that team.")
			return
		}
		team.Members = append(team.Members, map[string]any{"id": f.next() + 100, "username": name, "admin": false})
		writeJSON(w, 201, map[string]any{"username": name, "admin": false})
	})
	mux.HandleFunc("DELETE "+v1+"/teams/{t}/members/{u}", func(w http.ResponseWriter, r *http.Request) {
		team, ok := f.teams[idOf(r, "t")]
		if !ok {
			writeErr(w, 404, "The team does not exist.")
			return
		}
		kept := team.Members[:0]
		for _, m := range team.Members {
			if m["username"] != r.PathValue("u") {
				kept = append(kept, m)
			}
		}
		team.Members = kept
		writeJSON(w, 200, map[string]string{"message": "ok"})
	})
	mux.HandleFunc("POST "+v1+"/teams/{t}/members/{u}/admin", func(w http.ResponseWriter, r *http.Request) {
		team, ok := f.teams[idOf(r, "t")]
		if !ok || team.member(r.PathValue("u")) == nil {
			writeErr(w, 404, "The user does not exist.")
			return
		}
		m := team.member(r.PathValue("u"))
		m["admin"] = !m["admin"].(bool)
		writeJSON(w, 200, map[string]string{"message": "ok"})
	})

	// Link shares of project 1.
	mux.HandleFunc("PUT "+v1+"/projects/{p}/shares", func(w http.ResponseWriter, r *http.Request) {
		if idOf(r, "p") != 1 {
			writeErr(w, 404, "This project does not exist.")
			return
		}
		in := body(r)
		kind := 1
		if in["password"] != nil && in["password"] != "" {
			kind = 2
		}
		id := f.next()
		s := map[string]any{"id": id, "hash": fmt.Sprintf("hash%d", id), "name": in["name"], "permission": in["permission"], "sharing_type": kind}
		f.shares[id] = s
		writeJSON(w, 201, s)
	})
	mux.HandleFunc("GET "+v1+"/projects/{p}/shares/{s}", func(w http.ResponseWriter, r *http.Request) {
		s, ok := f.shares[idOf(r, "s")]
		if !ok || idOf(r, "p") != 1 {
			writeErr(w, 404, "This link share does not exist.")
			return
		}
		writeJSON(w, 200, s)
	})
	mux.HandleFunc("DELETE "+v1+"/projects/{p}/shares/{s}", func(w http.ResponseWriter, r *http.Request) {
		if _, ok := f.shares[idOf(r, "s")]; !ok {
			writeErr(w, 404, "This link share does not exist.")
			return
		}
		delete(f.shares, idOf(r, "s"))
		writeJSON(w, 200, map[string]string{"message": "ok"})
	})

	// Users (admin API).
	adminUser := func(w http.ResponseWriter, r *http.Request) map[string]any {
		if f.noLicence {
			writeErr(w, 404, "Not Found")
			return nil
		}
		return f.users[idOf(r, "u")]
	}
	mux.HandleFunc("GET "+v1+"/admin/users", func(w http.ResponseWriter, r *http.Request) {
		if f.noLicence {
			writeErr(w, 404, "Not Found")
			return
		}
		ids := make([]int, 0, len(f.users))
		for id := range f.users {
			ids = append(ids, id)
		}
		sort.Ints(ids)
		page, _ := strconv.Atoi(r.URL.Query().Get("page"))
		from, to := min((page-1)*2, len(ids)), min(page*2, len(ids))
		all := []map[string]any{}
		for _, id := range ids[from:to] {
			all = append(all, f.users[id])
		}
		w.Header().Set("x-pagination-total-pages", strconv.Itoa((len(ids)+1)/2))
		writeJSON(w, 200, all)
	})
	mux.HandleFunc("POST "+v1+"/admin/users", func(w http.ResponseWriter, r *http.Request) {
		if f.noLicence {
			writeErr(w, 404, "Not Found")
			return
		}
		in := body(r)
		f.lastCreate = in
		if f.echoSecrets {
			writeErr(w, 400, fmt.Sprintf("Invalid user. password %v token %s", in["password"], testJWT))
			return
		}
		if in["username"] == nil || in["username"] == "" || in["password"] == nil || in["password"] == "" {
			writeErr(w, 400, "username and password are required")
			return
		}
		for _, u := range f.users {
			if u["username"] == in["username"] {
				writeErr(w, 400, "A user with this username already exists.")
				return
			}
		}
		status := 1
		if in["skip_email_confirm"] == true {
			status = 0
		}
		isAdmin, _ := in["is_admin"].(bool)
		u := map[string]any{"id": f.next(), "username": in["username"], "email": in["email"], "name": in["name"], "is_admin": isAdmin, "status": status}
		if u["name"] == nil {
			u["name"] = ""
		}
		f.users[u["id"].(int)] = u // the password in `in` is dropped: the API never returns it
		writeJSON(w, 200, u)
	})
	mux.HandleFunc("PATCH "+v1+"/admin/users/{u}/admin", func(w http.ResponseWriter, r *http.Request) {
		u := adminUser(w, r)
		if f.noLicence {
			return
		}
		in := body(r)
		if u == nil || idOf(r, "u") == adminUserID {
			writeErr(w, 404, "The user does not exist.")
			return
		}
		if in["is_admin"] == nil {
			writeErr(w, 400, "is_admin is required")
			return
		}
		u["is_admin"] = in["is_admin"]
		writeJSON(w, 200, u)
	})
	mux.HandleFunc("PATCH "+v1+"/admin/users/{u}/status", func(w http.ResponseWriter, r *http.Request) {
		u := adminUser(w, r)
		if f.noLicence {
			return
		}
		in := body(r)
		if u == nil {
			writeErr(w, 404, "The user does not exist.")
			return
		}
		if f.failStatus {
			writeErr(w, 500, "boom")
			return
		}
		if in["status"] == nil {
			writeErr(w, 400, "status is required")
			return
		}
		u["status"] = in["status"]
		writeJSON(w, 200, u)
	})
	mux.HandleFunc("DELETE "+v1+"/admin/users/{u}", func(w http.ResponseWriter, r *http.Request) {
		u := adminUser(w, r)
		if f.noLicence {
			return
		}
		f.lastDeleteMode = r.URL.Query().Get("mode")
		if u == nil || idOf(r, "u") == adminUserID {
			writeErr(w, 404, "The user does not exist.")
			return
		}
		delete(f.users, idOf(r, "u"))
		w.WriteHeader(http.StatusNoContent)
	})

	srv := fakeVikunja(t, func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.requests = append(f.requests, r.Method+" "+r.URL.Path)
		mux.ServeHTTP(w, r)
	})
	resp := configure(t, sp(srv.URL), sp("admin"), sp(testPassword))
	if resp.Diagnostics.HasError() {
		t.Fatal(diagText(resp))
	}
	return f, resp.ResourceData.(*client.ClientWithResponses)
}

// harness calls a resource's CRUD methods with plain values.
type harness struct {
	t      *testing.T
	r      resource.Resource
	schema schema.Schema
	typ    tftypes.Object
}

func newHarness(t *testing.T, r resource.Resource, c *client.ClientWithResponses) *harness {
	t.Helper()
	ctx := context.Background()
	var sresp resource.SchemaResponse
	r.Schema(ctx, resource.SchemaRequest{}, &sresp)
	var cresp resource.ConfigureResponse
	r.(resource.ResourceWithConfigure).Configure(ctx, resource.ConfigureRequest{ProviderData: c}, &cresp)
	if cresp.Diagnostics.HasError() {
		t.Fatal(cresp.Diagnostics)
	}
	return &harness{t: t, r: r, schema: sresp.Schema, typ: sresp.Schema.Type().TerraformType(ctx).(tftypes.Object)}
}

// object builds an object value. Attributes missing from attrs are unknown
// when computed (a plan before apply) and null otherwise. Go values: string,
// int, bool, []string (a set of strings).
func (h *harness) object(attrs map[string]any) tftypes.Value {
	h.t.Helper()
	vals := map[string]tftypes.Value{}
	for name, typ := range h.typ.AttributeTypes {
		v, ok := attrs[name]
		switch {
		case !ok && h.schema.Attributes[name].IsComputed():
			vals[name] = tftypes.NewValue(typ, tftypes.UnknownValue)
		case !ok || v == nil:
			vals[name] = tftypes.NewValue(typ, nil)
		default:
			switch list := v.(type) {
			case []string:
				vals[name] = tftypes.NewValue(typ, stringElems(list))
			case map[string][]string: // a map of sets of strings
				entries := map[string]tftypes.Value{}
				for key, items := range list {
					entries[key] = tftypes.NewValue(typ.(tftypes.Map).ElementType, stringElems(items))
				}
				vals[name] = tftypes.NewValue(typ, entries)
			default:
				vals[name] = tftypes.NewValue(typ, v)
			}
		}
	}
	for name := range attrs {
		if _, ok := h.typ.AttributeTypes[name]; !ok {
			h.t.Fatalf("the schema has no attribute %q", name)
		}
	}
	return tftypes.NewValue(h.typ, vals)
}

func stringElems(list []string) []tftypes.Value {
	elems := []tftypes.Value{}
	for _, s := range list {
		elems = append(elems, tftypes.NewValue(tftypes.String, s))
	}
	return elems
}

func (h *harness) empty() tftypes.Value { return tftypes.NewValue(h.typ, nil) }

func (h *harness) create(plan tftypes.Value) (tftypes.Value, string) {
	h.t.Helper()
	resp := resource.CreateResponse{State: tfsdk.State{Schema: h.schema, Raw: h.empty()}}
	h.r.Create(context.Background(), resource.CreateRequest{Plan: tfsdk.Plan{Schema: h.schema, Raw: plan}}, &resp)
	return resp.State.Raw, diagString(resp.Diagnostics.Errors())
}

// read returns (state, "") and a null state when the resource is gone.
func (h *harness) read(state tftypes.Value) (tftypes.Value, string) {
	h.t.Helper()
	resp := resource.ReadResponse{State: tfsdk.State{Schema: h.schema, Raw: state}}
	h.r.Read(context.Background(), resource.ReadRequest{State: tfsdk.State{Schema: h.schema, Raw: state}}, &resp)
	return resp.State.Raw, diagString(resp.Diagnostics.Errors())
}

func (h *harness) update(plan, state tftypes.Value) (tftypes.Value, string) {
	h.t.Helper()
	resp := resource.UpdateResponse{State: tfsdk.State{Schema: h.schema, Raw: state}}
	h.r.Update(context.Background(), resource.UpdateRequest{
		Plan:  tfsdk.Plan{Schema: h.schema, Raw: plan},
		State: tfsdk.State{Schema: h.schema, Raw: state},
	}, &resp)
	return resp.State.Raw, diagString(resp.Diagnostics.Errors())
}

func (h *harness) delete(state tftypes.Value) string {
	h.t.Helper()
	resp := resource.DeleteResponse{State: tfsdk.State{Schema: h.schema, Raw: state}}
	h.r.Delete(context.Background(), resource.DeleteRequest{State: tfsdk.State{Schema: h.schema, Raw: state}}, &resp)
	return diagString(resp.Diagnostics.Errors())
}

func (h *harness) importState(id string) (tftypes.Value, string) {
	h.t.Helper()
	resp := resource.ImportStateResponse{State: tfsdk.State{Schema: h.schema, Raw: h.empty()}}
	h.r.(resource.ResourceWithImportState).ImportState(context.Background(), resource.ImportStateRequest{ID: id}, &resp)
	return resp.State.Raw, diagString(resp.Diagnostics.Errors())
}

func diagString[T interface {
	Summary() string
	Detail() string
}](ds []T) string {
	var parts []string
	for _, d := range ds {
		parts = append(parts, d.Summary()+": "+d.Detail())
	}
	return strings.Join(parts, "; ")
}

// attr returns an attribute of an object value as a Go value: string, int64,
// bool, []string (sets, sorted by the framework's order), or nil when null.
func (h *harness) attr(obj tftypes.Value, name string) any {
	h.t.Helper()
	var m map[string]tftypes.Value
	if err := obj.As(&m); err != nil {
		h.t.Fatalf("attr %s: %v", name, err)
	}
	v, ok := m[name]
	if !ok {
		h.t.Fatalf("no attribute %q", name)
	}
	if !v.IsKnown() {
		return "<unknown>"
	}
	if v.IsNull() {
		return nil
	}
	switch {
	case v.Type().Is(tftypes.String):
		var s string
		_ = v.As(&s)
		return s
	case v.Type().Is(tftypes.Bool):
		var b bool
		_ = v.As(&b)
		return b
	case v.Type().Is(tftypes.Number):
		n := new(big.Float)
		_ = v.As(&n)
		i, _ := n.Int64()
		return i
	}
	var elems []tftypes.Value
	if err := v.As(&elems); err != nil {
		h.t.Fatalf("attr %s: %v", name, err)
	}
	out := []string{}
	for _, e := range elems {
		var s string
		_ = e.As(&s)
		out = append(out, s)
	}
	return out
}

func (h *harness) mustCreate(plan tftypes.Value) tftypes.Value {
	h.t.Helper()
	st, errs := h.create(plan)
	if errs != "" {
		h.t.Fatalf("create: %s", errs)
	}
	return st
}

func (h *harness) mustRead(state tftypes.Value) tftypes.Value {
	h.t.Helper()
	st, errs := h.read(state)
	if errs != "" {
		h.t.Fatalf("read: %s", errs)
	}
	return st
}

func (h *harness) mustUpdate(plan, state tftypes.Value) tftypes.Value {
	h.t.Helper()
	st, errs := h.update(plan, state)
	if errs != "" {
		h.t.Fatalf("update: %s", errs)
	}
	return st
}

func (h *harness) mustDelete(state tftypes.Value) {
	h.t.Helper()
	if errs := h.delete(state); errs != "" {
		h.t.Fatalf("delete: %s", errs)
	}
}

func eq(t *testing.T, what string, got, want any) {
	t.Helper()
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("%s = %v, want %v", what, got, want)
	}
}
