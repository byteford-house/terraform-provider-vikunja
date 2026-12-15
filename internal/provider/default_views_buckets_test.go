package provider

import (
	"context"
	"encoding/json"
	"net/http"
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

// The tests in this file cover delete_default_views (vikunja_project) and
// delete_default_buckets (vikunja_project_view) against a stateful fake that
// behaves like Vikunja v2.8.0 where it matters here: a new project has four
// views, a new kanban view has three buckets (To-Do, Doing, Done), and the
// last bucket of a view cannot be deleted (HTTP 412). The acceptance tests
// (project_acc_test.go, project_view_acc_test.go) are the check against the
// real server.

type fakeBoardView struct {
	ID      int
	Kind    string
	Title   string
	Buckets []map[string]any
}

type fakeBoard struct {
	mu        sync.Mutex
	nextID    int
	projects  map[int]string
	views     map[int][]*fakeBoardView // by project id
	requests  []string
	failViews bool // DELETE of a view answers 500
	// failBucketDeletes is the number of bucket deletions that answer 500.
	failBucketDeletes int
}

func (f *fakeBoard) next() int { f.nextID++; return f.nextID }

func (f *fakeBoard) addView(project int, kind, title string) *fakeBoardView {
	v := &fakeBoardView{ID: f.next(), Kind: kind, Title: title}
	if kind == "kanban" {
		for i, name := range []string{"To-Do", "Doing", "Done"} {
			v.Buckets = append(v.Buckets, map[string]any{"id": f.next(), "title": name, "position": (i + 1) * 100})
		}
	}
	f.views[project] = append(f.views[project], v)
	return v
}

func (f *fakeBoard) view(project, id int) *fakeBoardView {
	for _, v := range f.views[project] {
		if v.ID == id {
			return v
		}
	}
	return nil
}

func (v *fakeBoardView) json() map[string]any {
	out := map[string]any{"id": v.ID, "title": v.Title, "view_kind": v.Kind, "position": 100}
	if len(v.Buckets) > 0 {
		out["default_bucket_id"] = v.Buckets[0]["id"]
		out["done_bucket_id"] = v.Buckets[len(v.Buckets)-1]["id"]
	}
	return out
}

// calls returns the requests that start with the given method and contain
// the given path part.
func (f *fakeBoard) calls(method, part string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, r := range f.requests {
		if strings.HasPrefix(r, method+" ") && strings.Contains(r, part) {
			out = append(out, r)
		}
	}
	return out
}

func (f *fakeBoard) viewTitles(project int) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := []string{}
	for _, v := range f.views[project] {
		out = append(out, v.Title)
	}
	return out
}

func (f *fakeBoard) bucketTitles(project, view int) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := []string{}
	if v := f.view(project, view); v != nil {
		for _, b := range v.Buckets {
			out = append(out, b["title"].(string))
		}
	}
	return out
}

func newFakeBoard(t *testing.T) (*fakeBoard, *client.ClientWithResponses) {
	t.Helper()
	f := &fakeBoard{projects: map[int]string{}, views: map[int][]*fakeBoardView{}}
	mux := http.NewServeMux()
	const v1 = "/api/v1"
	idOf := func(r *http.Request, name string) int { n, _ := strconv.Atoi(r.PathValue(name)); return n }
	body := func(r *http.Request) map[string]any {
		m := map[string]any{}
		_ = json.NewDecoder(r.Body).Decode(&m)
		return m
	}
	project := func(id int) map[string]any {
		return map[string]any{"id": id, "title": f.projects[id], "description": "", "identifier": "", "hex_color": ""}
	}

	mux.HandleFunc("PUT "+v1+"/projects", func(w http.ResponseWriter, r *http.Request) {
		in := body(r)
		id := f.next()
		f.projects[id] = in["title"].(string)
		for _, d := range []struct{ kind, title string }{{"list", "List"}, {"gantt", "Gantt"}, {"table", "Table"}, {"kanban", "Kanban"}} {
			f.addView(id, d.kind, d.title)
		}
		writeJSON(w, 201, project(id))
	})
	mux.HandleFunc("GET "+v1+"/projects/{p}", func(w http.ResponseWriter, r *http.Request) {
		if _, ok := f.projects[idOf(r, "p")]; !ok {
			writeErr(w, 404, "This project does not exist.")
			return
		}
		writeJSON(w, 200, project(idOf(r, "p")))
	})
	mux.HandleFunc("POST "+v1+"/projects/{p}", func(w http.ResponseWriter, r *http.Request) {
		in := body(r)
		f.projects[idOf(r, "p")] = in["title"].(string)
		writeJSON(w, 200, project(idOf(r, "p")))
	})
	mux.HandleFunc("GET "+v1+"/projects/{p}/views", func(w http.ResponseWriter, r *http.Request) {
		out := []map[string]any{}
		for _, v := range f.views[idOf(r, "p")] {
			out = append(out, v.json())
		}
		writeJSON(w, 200, out)
	})
	mux.HandleFunc("PUT "+v1+"/projects/{p}/views", func(w http.ResponseWriter, r *http.Request) {
		in := body(r)
		v := f.addView(idOf(r, "p"), in["view_kind"].(string), in["title"].(string))
		writeJSON(w, 201, v.json())
	})
	mux.HandleFunc("GET "+v1+"/projects/{p}/views/{v}", func(w http.ResponseWriter, r *http.Request) {
		v := f.view(idOf(r, "p"), idOf(r, "v"))
		if v == nil {
			writeErr(w, 404, "This project view does not exist.")
			return
		}
		writeJSON(w, 200, v.json())
	})
	mux.HandleFunc("POST "+v1+"/projects/{p}/views/{v}", func(w http.ResponseWriter, r *http.Request) {
		v := f.view(idOf(r, "p"), idOf(r, "v"))
		if v == nil {
			writeErr(w, 404, "This project view does not exist.")
			return
		}
		v.Title, _ = body(r)["title"].(string)
		writeJSON(w, 200, v.json())
	})
	mux.HandleFunc("DELETE "+v1+"/projects/{p}/views/{v}", func(w http.ResponseWriter, r *http.Request) {
		if f.failViews {
			writeErr(w, 500, "boom")
			return
		}
		p := idOf(r, "p")
		kept := []*fakeBoardView{}
		found := false
		for _, v := range f.views[p] {
			if v.ID == idOf(r, "v") {
				found = true
				continue
			}
			kept = append(kept, v)
		}
		if !found {
			writeErr(w, 404, "This project view does not exist.")
			return
		}
		f.views[p] = kept // Vikunja has no rule that keeps the last view
		writeJSON(w, 200, map[string]string{"message": "ok"})
	})
	mux.HandleFunc("GET "+v1+"/projects/{p}/views/{v}/buckets", func(w http.ResponseWriter, r *http.Request) {
		v := f.view(idOf(r, "p"), idOf(r, "v"))
		if v == nil {
			writeErr(w, 404, "This project view does not exist.")
			return
		}
		writeJSON(w, 200, append([]map[string]any{}, v.Buckets...))
	})
	mux.HandleFunc("PUT "+v1+"/projects/{p}/views/{v}/buckets", func(w http.ResponseWriter, r *http.Request) {
		v := f.view(idOf(r, "p"), idOf(r, "v"))
		if v == nil {
			writeErr(w, 404, "This project view does not exist.")
			return
		}
		in := body(r)
		b := map[string]any{"id": f.next(), "title": in["title"], "limit": 0, "position": 1000 + len(v.Buckets)}
		v.Buckets = append(v.Buckets, b)
		writeJSON(w, 201, b)
	})
	mux.HandleFunc("DELETE "+v1+"/projects/{p}/views/{v}/buckets/{b}", func(w http.ResponseWriter, r *http.Request) {
		v := f.view(idOf(r, "p"), idOf(r, "v"))
		if v == nil {
			writeErr(w, 404, "This project view does not exist.")
			return
		}
		if f.failBucketDeletes > 0 {
			f.failBucketDeletes--
			writeErr(w, 500, "boom")
			return
		}
		if len(v.Buckets) <= 1 {
			writeErr(w, 412, "You cannot delete the last bucket on a project view.")
			return
		}
		kept := []map[string]any{}
		for _, b := range v.Buckets {
			if b["id"] != idOf(r, "b") {
				kept = append(kept, b)
			}
		}
		v.Buckets = kept
		writeJSON(w, 200, map[string]string{"message": "ok"})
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

// withAttr returns obj with one attribute replaced by a bool: the plan of an
// update that only changes that attribute.
func withAttr(t *testing.T, h *harness, obj tftypes.Value, name string, v bool) tftypes.Value {
	t.Helper()
	var attrs map[string]tftypes.Value
	if err := obj.As(&attrs); err != nil {
		t.Fatal(err)
	}
	attrs[name] = tftypes.NewValue(tftypes.Bool, v)
	return tftypes.NewValue(h.typ, attrs)
}

func eqList(t *testing.T, what string, got, want []string) {
	t.Helper()
	eq(t, what, strings.Join(got, ","), strings.Join(want, ","))
}

var allDefaultViews = []string{"List", "Gantt", "Table", "Kanban"}

// A project with delete_default_views = true loses the four views right
// after it is created; the option is kept in the state.
func TestProjectCreateDeletesDefaultViews(t *testing.T) {
	f, c := newFakeBoard(t)
	h := newHarness(t, NewProjectResource(), c)

	st := h.mustCreate(h.object(map[string]any{"title": "p", "delete_default_views": true}))
	id := int(h.attr(st, "id").(int64))
	eqList(t, "views after create", f.viewTitles(id), nil)
	eq(t, "delete_default_views in state", h.attr(st, "delete_default_views"), true)
	eq(t, "DELETE view calls", len(f.calls("DELETE", "/views/")), 4)

	// Views that are created later (vikunja_project_view) are not touched.
	vh := newHarness(t, NewProjectViewResource(), c)
	vh.mustCreate(vh.object(map[string]any{"project_id": id, "title": "mine", "view_kind": "list"}))
	eqList(t, "views after a declared view", f.viewTitles(id), []string{"mine"})
}

// With the option unset or false nothing is deleted: today's behaviour.
func TestProjectCreateKeepsDefaultViewsByDefault(t *testing.T) {
	for name, attrs := range map[string]map[string]any{
		"unset": {"title": "p"},
		"false": {"title": "p", "delete_default_views": false},
	} {
		t.Run(name, func(t *testing.T) {
			f, c := newFakeBoard(t)
			h := newHarness(t, NewProjectResource(), c)
			st := h.mustCreate(h.object(attrs))
			id := int(h.attr(st, "id").(int64))
			eqList(t, "views", f.viewTitles(id), allDefaultViews)
			eq(t, "DELETE view calls", len(f.calls("DELETE", "/views/")), 0)
		})
	}
}

// The option acts only on creation: Read, Update and Import of an existing
// project delete nothing, even when the option is true in the plan.
func TestProjectDeleteDefaultViewsActsOnlyOnCreate(t *testing.T) {
	f, c := newFakeBoard(t)
	h := newHarness(t, NewProjectResource(), c)

	// Created without the option (a state like the ones of v0.1.0: the
	// attribute is null), then the option is set to true.
	st := h.mustCreate(h.object(map[string]any{"title": "p"}))
	id := int(h.attr(st, "id").(int64))
	eq(t, "delete_default_views in the old state", h.attr(st, "delete_default_views"), nil)
	st = h.mustRead(st)
	eq(t, "delete_default_views after Read", h.attr(st, "delete_default_views"), nil)

	plan := h.object(map[string]any{"id": id, "title": "p renamed", "delete_default_views": true})
	st = h.mustUpdate(plan, st)
	eq(t, "delete_default_views after Update", h.attr(st, "delete_default_views"), true)
	st = h.mustRead(st)
	eq(t, "delete_default_views after Read", h.attr(st, "delete_default_views"), true)

	// An imported project has no option in its state.
	imp, errs := h.importState(strconv.Itoa(id))
	if errs != "" {
		t.Fatal(errs)
	}
	imp = h.mustRead(imp)
	eq(t, "delete_default_views after import", h.attr(imp, "delete_default_views"), nil)

	eqList(t, "views", f.viewTitles(id), allDefaultViews)
	eq(t, "DELETE view calls", len(f.calls("DELETE", "/views/")), 0)
}

// A failing view deletion is an error, and the project stays in the state
// (Terraform marks it tainted) instead of becoming an orphan.
func TestProjectCreateDeleteDefaultViewsFailure(t *testing.T) {
	f, c := newFakeBoard(t)
	f.failViews = true
	h := newHarness(t, NewProjectResource(), c)
	st, errs := h.create(h.object(map[string]any{"title": "p", "delete_default_views": true}))
	if !strings.Contains(errs, "Deleting the default views failed") || !strings.Contains(errs, "500") {
		t.Fatalf("errors = %q", errs)
	}
	if st.IsNull() || h.attr(st, "id") == nil {
		t.Errorf("the project must stay in the state, got %v", st)
	}
}

// A view with delete_default_buckets deletes nothing when it is created (the
// last bucket cannot be deleted); the first declared bucket deletes the
// three defaults; the next buckets only add themselves.
func TestKanbanBucketCreateDeletesDefaultBuckets(t *testing.T) {
	f, c := newFakeBoard(t)
	ph := newHarness(t, NewProjectResource(), c)
	vh := newHarness(t, NewProjectViewResource(), c)
	bh := newHarness(t, NewKanbanBucketResource(), c)

	pst := ph.mustCreate(ph.object(map[string]any{"title": "p", "delete_default_views": true}))
	pid := int(ph.attr(pst, "id").(int64))
	vst := vh.mustCreate(vh.object(map[string]any{"project_id": pid, "title": "board", "view_kind": "kanban", "delete_default_buckets": true}))
	vid := int(vh.attr(vst, "view_id").(int64))
	eq(t, "delete_default_buckets in state", vh.attr(vst, "delete_default_buckets"), true)
	eqList(t, "buckets after the view", f.bucketTitles(pid, vid), []string{"To-Do", "Doing", "Done"})
	eq(t, "DELETE bucket calls after the view", len(f.calls("DELETE", "/buckets/")), 0)

	bucket := func(title string) map[string]any {
		return map[string]any{"project_id": pid, "view_id": vid, "title": title}
	}
	bst := bh.mustCreate(bh.object(bucket("Review")))
	eqList(t, "buckets after the first bucket", f.bucketTitles(pid, vid), []string{"Review"})
	eq(t, "DELETE bucket calls", len(f.calls("DELETE", "/buckets/")), 3)
	eq(t, "bucket title in state", bh.attr(bst, "title"), "Review")

	bh.mustCreate(bh.object(bucket("Blocked")))
	eqList(t, "buckets after the second bucket", f.bucketTitles(pid, vid), []string{"Review", "Blocked"})
	eq(t, "DELETE bucket calls", len(f.calls("DELETE", "/buckets/")), 3)
}

// Without the option, or with it false, the defaults stay next to the
// declared buckets: today's behaviour.
func TestKanbanBucketCreateKeepsDefaultBucketsByDefault(t *testing.T) {
	for name, extra := range map[string]map[string]any{"unset": {}, "false": {"delete_default_buckets": false}} {
		t.Run(name, func(t *testing.T) {
			f, c := newFakeBoard(t)
			ph := newHarness(t, NewProjectResource(), c)
			vh := newHarness(t, NewProjectViewResource(), c)
			bh := newHarness(t, NewKanbanBucketResource(), c)
			pid := int(ph.attr(ph.mustCreate(ph.object(map[string]any{"title": "p"})), "id").(int64))
			attrs := map[string]any{"project_id": pid, "title": "board", "view_kind": "kanban"}
			for k, v := range extra {
				attrs[k] = v
			}
			vid := int(vh.attr(vh.mustCreate(vh.object(attrs)), "view_id").(int64))
			bh.mustCreate(bh.object(map[string]any{"project_id": pid, "view_id": vid, "title": "Review"}))
			eqList(t, "buckets", f.bucketTitles(pid, vid), []string{"To-Do", "Doing", "Done", "Review"})
			eq(t, "DELETE bucket calls", len(f.calls("DELETE", "/buckets/")), 0)
		})
	}
}

// The option acts only when the view is created: a view that exists (created
// without it, imported, or read) loses no bucket when it is set later, and a
// bucket created in it deletes nothing.
func TestViewDeleteDefaultBucketsActsOnlyOnCreate(t *testing.T) {
	f, c := newFakeBoard(t)
	ph := newHarness(t, NewProjectResource(), c)
	vh := newHarness(t, NewProjectViewResource(), c)
	bh := newHarness(t, NewKanbanBucketResource(), c)

	pid := int(ph.attr(ph.mustCreate(ph.object(map[string]any{"title": "p"})), "id").(int64))
	vst := vh.mustCreate(vh.object(map[string]any{"project_id": pid, "title": "board", "view_kind": "kanban"}))
	vid := int(vh.attr(vst, "view_id").(int64))
	eq(t, "delete_default_buckets in the old state", vh.attr(vst, "delete_default_buckets"), nil)

	// The option is set to true on the existing view.
	vst = vh.mustUpdate(withAttr(t, vh, vst, "delete_default_buckets", true), vst)
	vst = vh.mustRead(vst)
	eq(t, "delete_default_buckets after Update and Read", vh.attr(vst, "delete_default_buckets"), true)

	// An imported view has no option in its state.
	imp, errs := vh.importState(strconv.Itoa(pid) + "/" + strconv.Itoa(vid))
	if errs != "" {
		t.Fatal(errs)
	}
	imp = vh.mustRead(imp)
	eq(t, "delete_default_buckets after import", vh.attr(imp, "delete_default_buckets"), nil)

	bh.mustCreate(bh.object(map[string]any{"project_id": pid, "view_id": vid, "title": "Review"}))
	eqList(t, "buckets", f.bucketTitles(pid, vid), []string{"To-Do", "Doing", "Done", "Review"})
	eq(t, "DELETE bucket calls", len(f.calls("DELETE", "/buckets/")), 0)
}

// The default buckets of a view are known to the process only until the next
// bucket of that view is created, and only the buckets of that view.
func TestDefaultBucketsOfOneViewAreNotMixedWithAnother(t *testing.T) {
	f, c := newFakeBoard(t)
	ph := newHarness(t, NewProjectResource(), c)
	vh := newHarness(t, NewProjectViewResource(), c)
	bh := newHarness(t, NewKanbanBucketResource(), c)

	pid := int(ph.attr(ph.mustCreate(ph.object(map[string]any{"title": "p"})), "id").(int64))
	mk := func(del bool) int {
		attrs := map[string]any{"project_id": pid, "title": "board", "view_kind": "kanban"}
		if del {
			attrs["delete_default_buckets"] = true
		}
		return int(vh.attr(vh.mustCreate(vh.object(attrs)), "view_id").(int64))
	}
	keep, drop := mk(false), mk(true)
	bh.mustCreate(bh.object(map[string]any{"project_id": pid, "view_id": keep, "title": "A"}))
	bh.mustCreate(bh.object(map[string]any{"project_id": pid, "view_id": drop, "title": "B"}))
	eqList(t, "buckets of the view without the option", f.bucketTitles(pid, keep), []string{"To-Do", "Doing", "Done", "A"})
	eqList(t, "buckets of the view with the option", f.bucketTitles(pid, drop), []string{"B"})
}

// Destroying the last declared bucket of a view must not block the destroy
// of the view and the project: Vikunja answers 412 and the bucket goes with
// the view, so the bucket is dropped from the state (with a warning). A 412
// for a bucket that is not the last one stays an error.
func TestKanbanBucketDeleteOfLastBucket(t *testing.T) {
	f, c := newFakeBoard(t)
	ph := newHarness(t, NewProjectResource(), c)
	vh := newHarness(t, NewProjectViewResource(), c)
	bh := newHarness(t, NewKanbanBucketResource(), c)

	pid := int(ph.attr(ph.mustCreate(ph.object(map[string]any{"title": "p"})), "id").(int64))
	vid := int(vh.attr(vh.mustCreate(vh.object(map[string]any{"project_id": pid, "title": "board", "view_kind": "kanban", "delete_default_buckets": true})), "view_id").(int64))
	a := bh.mustCreate(bh.object(map[string]any{"project_id": pid, "view_id": vid, "title": "A"}))
	b := bh.mustCreate(bh.object(map[string]any{"project_id": pid, "view_id": vid, "title": "B"}))

	bh.mustDelete(a)
	eqList(t, "buckets after deleting A", f.bucketTitles(pid, vid), []string{"B"})
	bh.mustDelete(b) // the last one: no error
	eqList(t, "the last bucket stays in Vikunja", f.bucketTitles(pid, vid), []string{"B"})

	// 412 although the view has more buckets: not the last-bucket rule.
	srv := fakeVikunja(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodDelete:
			writeErr(w, 412, "Invalid Data")
		default:
			writeJSON(w, 200, []map[string]any{{"id": 1, "title": "x"}, {"id": 2, "title": "y"}})
		}
	})
	resp := configure(t, sp(srv.URL), sp("admin"), sp(testPassword))
	if resp.Diagnostics.HasError() {
		t.Fatal(diagText(resp))
	}
	h2 := newHarness(t, NewKanbanBucketResource(), resp.ResourceData.(*client.ClientWithResponses))
	state := h2.object(map[string]any{"id": "1/2/1", "project_id": 1, "view_id": 2, "bucket_id": 1, "title": "x", "limit": 0, "position": 1})
	if errs := h2.delete(state); !strings.Contains(errs, "Deleting kanban bucket failed") {
		t.Errorf("delete errors = %q, want the 412 to be an error", errs)
	}
}

// A failing deletion of the default buckets is an error on the bucket that
// triggered it; that bucket stays in the state (tainted by Terraform), and
// the next bucket of the view deletes the defaults that are left.
func TestKanbanBucketCreateDeleteDefaultBucketsFailure(t *testing.T) {
	f, c := newFakeBoard(t)
	ph := newHarness(t, NewProjectResource(), c)
	vh := newHarness(t, NewProjectViewResource(), c)
	bh := newHarness(t, NewKanbanBucketResource(), c)
	pid := int(ph.attr(ph.mustCreate(ph.object(map[string]any{"title": "p"})), "id").(int64))
	vid := int(vh.attr(vh.mustCreate(vh.object(map[string]any{"project_id": pid, "title": "board", "view_kind": "kanban", "delete_default_buckets": true})), "view_id").(int64))

	// The client repeats a write that fails with a transient 500, so the
	// failure has to outlast the retries.
	f.mu.Lock()
	f.failBucketDeletes = 100
	f.mu.Unlock()
	st, errs := bh.create(bh.object(map[string]any{"project_id": pid, "view_id": vid, "title": "A"}))
	if !strings.Contains(errs, "Deleting the default buckets failed") || !strings.Contains(errs, "500") {
		t.Fatalf("errors = %q", errs)
	}
	if st.IsNull() || bh.attr(st, "bucket_id") == nil {
		t.Errorf("the bucket must stay in the state, got %v", st)
	}
	eqList(t, "buckets after the failure", f.bucketTitles(pid, vid), []string{"To-Do", "Doing", "Done", "A"})

	f.mu.Lock()
	f.failBucketDeletes = 0
	f.mu.Unlock()
	bh.mustCreate(bh.object(map[string]any{"project_id": pid, "view_id": vid, "title": "B"}))
	eqList(t, "buckets after the retry", f.bucketTitles(pid, vid), []string{"A", "B"})
}

// Schema: both options are plain optional bools. Not computed, no default
// and no plan modifier (so no RequiresReplace), which is what makes a
// configuration that does not set them plan no change for the state of an
// older provider version, where the attribute does not exist (null).
func TestDefaultOptionsAreOptionalBoolsWithoutPlanModifiers(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		res  resource.Resource
		attr string
	}{
		{NewProjectResource(), "delete_default_views"},
		{NewProjectViewResource(), "delete_default_buckets"},
	} {
		var s resource.SchemaResponse
		tc.res.Schema(ctx, resource.SchemaRequest{}, &s)
		a, ok := s.Schema.Attributes[tc.attr].(schema.BoolAttribute)
		if !ok {
			t.Fatalf("%s is not a bool attribute: %T", tc.attr, s.Schema.Attributes[tc.attr])
		}
		if !a.Optional || a.Required || a.Computed || a.Default != nil || len(a.PlanModifiers) != 0 || a.Sensitive {
			t.Errorf("%s = %+v, want a plain optional bool", tc.attr, a)
		}
	}
}

// delete_default_buckets on a view that is not kanban can never act: it is
// rejected when the configuration is validated.
func TestViewValidateConfigRejectsBucketsOnOtherKinds(t *testing.T) {
	ctx := context.Background()
	_, c := newFakeBoard(t)
	h := newHarness(t, NewProjectViewResource(), c)
	for _, tc := range []struct {
		kind    string
		del     any
		wantErr bool
	}{
		{"list", true, true},
		{"gantt", true, true},
		{"table", true, true},
		{"kanban", true, false},
		{"list", false, false},
		{"list", nil, false},
	} {
		cfg := h.object(map[string]any{"project_id": 1, "title": "t", "view_kind": tc.kind, "delete_default_buckets": tc.del})
		var resp resource.ValidateConfigResponse
		h.r.(resource.ResourceWithValidateConfig).ValidateConfig(ctx, resource.ValidateConfigRequest{Config: tfsdk.Config{Schema: h.schema, Raw: cfg}}, &resp)
		if got := resp.Diagnostics.HasError(); got != tc.wantErr {
			t.Errorf("view_kind %s, delete_default_buckets %v: error = %v, want %v", tc.kind, tc.del, got, tc.wantErr)
		}
	}
}
