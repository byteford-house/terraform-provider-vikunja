package provider

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/byteford-house/terraform-provider-vikunja/internal/client"
)

// Unit tests for is_default_bucket / is_done_bucket on vikunja_kanban_bucket.
// They run the resource's CRUD methods against a stateful fake of the view and
// bucket endpoints that follows Vikunja v2.8.0 where it matters here:
//   - a view update stores the ids it is sent, and replaces the filter, so a
//     body that leaves them out resets them (project_view.go, Update),
//   - an id of a bucket of another view is rejected, an id of the stored value
//     or of a bucket that is gone becomes 0 (resolveBucketID),
//   - deleting the default or done bucket resets that setting to 0, and the
//     last bucket of a view cannot be deleted (kanban.go, Bucket.Delete).

type fakeMarkerView struct {
	ID, DefaultBucketID, DoneBucketID int
	Title, Filter                     string
}

type fakeMarkerAPI struct {
	mu       sync.Mutex
	view     fakeMarkerView
	buckets  map[int]string // id -> title
	nextID   int
	requests []string
	// getViewDelay widens the window between a client's GET and POST of the
	// view, so that two unsynchronised read-modify-write cycles interleave.
	getViewDelay time.Duration
	// rejectViewWrite makes the view update answer 400.
	rejectViewWrite bool
}

const (
	boardProject = 7
	boardView    = 21
	todoBucket   = 40 // Vikunja's To-Do, the default bucket of a new view
	doingBucket  = 41
	doneBucket   = 42 // Vikunja's Done, the done bucket of a new view
)

func (f *fakeMarkerAPI) viewJSON() map[string]any {
	return map[string]any{
		"id": f.view.ID, "title": f.view.Title, "view_kind": "kanban", "position": 400,
		"filter":                    map[string]any{"filter": f.view.Filter},
		"bucket_configuration_mode": "manual",
		"default_bucket_id":         f.view.DefaultBucketID, "done_bucket_id": f.view.DoneBucketID,
	}
}

// viewRequests counts the requests that touched the view itself.
func (f *fakeMarkerAPI) viewRequests() (reads, writes int) {
	for _, r := range f.requests {
		switch r {
		case "GET /api/v1/projects/7/views/21":
			reads++
		case "POST /api/v1/projects/7/views/21":
			writes++
		}
	}
	return
}

// viewRequestsLocked is viewRequests for a test that runs while the fake
// serves requests.
func (f *fakeMarkerAPI) viewRequestsLocked() (reads, writes int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.viewRequests()
}

func newFakeMarkerBoard(t *testing.T) (*fakeMarkerAPI, *client.ClientWithResponses) {
	t.Helper()
	f := &fakeMarkerAPI{
		view:    fakeMarkerView{ID: boardView, Title: "Board", Filter: "done = false", DefaultBucketID: todoBucket, DoneBucketID: doneBucket},
		buckets: map[int]string{todoBucket: "To-Do", doingBucket: "Doing", doneBucket: "Done"},
		nextID:  100,
	}
	srv := fakeVikunja(t, func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.requests = append(f.requests, r.Method+" "+r.URL.Path)
		delay := f.getViewDelay
		f.mu.Unlock()
		if r.Method == http.MethodGet && r.URL.Path == "/api/v1/projects/7/views/21" && delay > 0 {
			f.mu.Lock()
			body := f.viewJSON()
			f.mu.Unlock()
			time.Sleep(delay) // the answer is already fixed: a later POST may overwrite newer data
			writeJSON(w, 200, body)
			return
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		f.serve(w, r)
	})
	resp := configure(t, sp(srv.URL), sp("admin"), sp(testPassword))
	if resp.Diagnostics.HasError() {
		t.Fatal(diagText(resp))
	}
	return f, resp.ResourceData.(*client.ClientWithResponses)
}

func (f *fakeMarkerAPI) serve(w http.ResponseWriter, r *http.Request) {
	const views = "/api/v1/projects/7/views/21"
	path := r.URL.Path
	bucketID := 0
	if rest, ok := strings.CutPrefix(path, views+"/buckets/"); ok {
		bucketID, _ = strconv.Atoi(rest)
		path = views + "/buckets/{b}"
	}
	switch r.Method + " " + path {
	case "GET " + views:
		writeJSON(w, 200, f.viewJSON())
	case "POST " + views:
		if f.rejectViewWrite {
			writeErr(w, 400, "The bucket does not belong to this project view.")
			return
		}
		var in struct {
			Title           string `json:"title"`
			DefaultBucketID int    `json:"default_bucket_id"`
			DoneBucketID    int    `json:"done_bucket_id"`
			Filter          *struct {
				Filter string `json:"filter"`
			} `json:"filter"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		resolve := func(incoming, stored int) (int, bool) {
			if incoming == 0 {
				return 0, true
			}
			if _, ok := f.buckets[incoming]; ok {
				return incoming, true
			}
			return 0, incoming == stored // a bucket that is gone is only accepted as the stored value
		}
		def, ok1 := resolve(in.DefaultBucketID, f.view.DefaultBucketID)
		done, ok2 := resolve(in.DoneBucketID, f.view.DoneBucketID)
		if !ok1 || !ok2 {
			writeErr(w, 400, "The bucket does not belong to this project view.")
			return
		}
		f.view.Title, f.view.DefaultBucketID, f.view.DoneBucketID = in.Title, def, done
		f.view.Filter = ""
		if in.Filter != nil {
			f.view.Filter = in.Filter.Filter
		}
		writeJSON(w, 200, f.viewJSON())
	case "GET " + views + "/buckets":
		list := []map[string]any{}
		for id, title := range f.buckets {
			list = append(list, map[string]any{"id": id, "title": title, "limit": 0, "position": id})
		}
		writeJSON(w, 200, list)
	case "PUT " + views + "/buckets":
		var in struct {
			Title string `json:"title"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		f.nextID++
		f.buckets[f.nextID] = in.Title
		writeJSON(w, 201, map[string]any{"id": f.nextID, "title": in.Title, "limit": 0, "position": f.nextID})
	case "POST " + views + "/buckets/{b}":
		var in struct {
			Title string `json:"title"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		if _, ok := f.buckets[bucketID]; !ok {
			writeErr(w, 404, "The bucket does not exist.")
			return
		}
		f.buckets[bucketID] = in.Title
		writeJSON(w, 200, map[string]any{"id": bucketID, "title": in.Title, "limit": 0, "position": bucketID})
	case "DELETE " + views + "/buckets/{b}":
		if _, ok := f.buckets[bucketID]; !ok {
			writeErr(w, 404, "The bucket does not exist.")
			return
		}
		if len(f.buckets) <= 1 {
			writeErr(w, 412, "You cannot remove the last bucket on this project.")
			return
		}
		if f.view.DefaultBucketID == bucketID {
			f.view.DefaultBucketID = 0
		}
		if f.view.DoneBucketID == bucketID {
			f.view.DoneBucketID = 0
		}
		delete(f.buckets, bucketID)
		writeJSON(w, 200, map[string]string{"message": "ok"})
	default:
		writeErr(w, 500, "unexpected request "+r.Method+" "+r.URL.Path)
	}
}

// bucketPlan is a plan of a new bucket of the fake board; marks sets
// is_default_bucket / is_done_bucket (a missing key leaves them null).
func bucketPlan(h *harness, title string, marks map[string]any) tftypes.Value {
	attrs := map[string]any{"project_id": boardProject, "view_id": boardView, "title": title, "limit": 0}
	for k, v := range marks {
		attrs[k] = v
	}
	return h.object(attrs)
}

func (f *fakeMarkerAPI) markers() (def, done int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.view.DefaultBucketID, f.view.DoneBucketID
}

func TestBucketMarkersSetTheViewsDefaultAndDoneBucket(t *testing.T) {
	f, c := newFakeMarkerBoard(t)
	h := newHarness(t, NewKanbanBucketResource(), c)

	backlog := h.mustCreate(bucketPlan(h, "Backlog", map[string]any{"is_default_bucket": true}))
	finished := h.mustCreate(bucketPlan(h, "Finished", map[string]any{"is_done_bucket": true}))

	def, done := f.markers()
	eq(t, "default_bucket_id of the view", def, h.attr(backlog, "bucket_id"))
	eq(t, "done_bucket_id of the view", done, h.attr(finished, "bucket_id"))
	eq(t, "is_default_bucket in state", h.attr(backlog, "is_default_bucket"), true)
	eq(t, "is_done_bucket in state", h.attr(finished, "is_done_bucket"), true)
	if h.attr(backlog, "is_done_bucket") != nil || h.attr(finished, "is_default_bucket") != nil {
		t.Error("a marker that is not configured must stay null")
	}
	// The view update must not lose what the view resource manages.
	if f.view.Title != "Board" || f.view.Filter != "done = false" {
		t.Errorf("view after marking = %+v; title and filter must be kept", f.view)
	}

	// A refresh keeps the markers when the view still points at the bucket.
	backlog = h.mustRead(backlog)
	eq(t, "is_default_bucket after read", h.attr(backlog, "is_default_bucket"), true)
}

func TestOneBucketCanBeDefaultAndDone(t *testing.T) {
	f, c := newFakeMarkerBoard(t)
	h := newHarness(t, NewKanbanBucketResource(), c)
	st := h.mustCreate(bucketPlan(h, "Only", map[string]any{"is_default_bucket": true, "is_done_bucket": true}))
	def, done := f.markers()
	id := h.attr(st, "bucket_id")
	eq(t, "default", def, id)
	eq(t, "done", done, id)
}

func TestBucketsWithoutMarkersLeaveTheViewAlone(t *testing.T) {
	f, c := newFakeMarkerBoard(t)
	h := newHarness(t, NewKanbanBucketResource(), c)

	// null and false are both "do not manage": no request touches the view.
	a := h.mustCreate(bucketPlan(h, "A", nil))
	b := h.mustCreate(bucketPlan(h, "B", map[string]any{"is_default_bucket": false, "is_done_bucket": false}))
	a = h.mustRead(a)
	b = h.mustRead(b)
	upd := bucketPlan(h, "A2", nil)
	a = h.mustUpdate(withState(upd, a), a)

	if reads, writes := f.viewRequests(); reads != 0 || writes != 0 {
		t.Errorf("view requests = %d reads, %d writes; want none without markers", reads, writes)
	}
	def, done := f.markers()
	eq(t, "default stays To-Do", def, todoBucket)
	eq(t, "done stays Done", done, doneBucket)
	if h.attr(a, "is_default_bucket") != nil || h.attr(a, "is_done_bucket") != nil {
		t.Error("unset markers must stay null in state (no diff for state written by the previous release)")
	}
	eq(t, "explicit false stays false", h.attr(b, "is_default_bucket"), false)
}

func TestMovingTheMarkerMovesTheViewsSetting(t *testing.T) {
	f, c := newFakeMarkerBoard(t)
	h := newHarness(t, NewKanbanBucketResource(), c)
	a := h.mustCreate(bucketPlan(h, "A", map[string]any{"is_default_bucket": true, "is_done_bucket": true}))
	b := h.mustCreate(bucketPlan(h, "B", nil))
	idA, idB := h.attr(a, "bucket_id"), h.attr(b, "bucket_id")
	def, done := f.markers()
	eq(t, "default before", def, idA)
	eq(t, "done before", done, idA)

	// The marker moves to B and is removed from A. Either order of the two
	// updates must end with B as default and done, because A's update never
	// writes the view when A is not the marked bucket any more.
	for _, bFirst := range []bool{true, false} {
		moveB := func() {
			plan := bucketPlan(h, "B", map[string]any{"is_default_bucket": true, "is_done_bucket": true})
			b = h.mustUpdate(withState(plan, b), b)
		}
		dropA := func() {
			plan := bucketPlan(h, "A", map[string]any{"is_default_bucket": false, "is_done_bucket": nil})
			a = h.mustUpdate(withState(plan, a), a)
		}
		// reset to the starting point for the second order
		f.mu.Lock()
		f.view.DefaultBucketID, f.view.DoneBucketID = int(idA.(int64)), int(idA.(int64))
		f.mu.Unlock()
		if bFirst {
			moveB()
			dropA()
		} else {
			dropA()
			moveB()
		}
		def, done := f.markers()
		eq(t, fmt.Sprintf("default after the move (B first: %v)", bFirst), def, idB)
		eq(t, fmt.Sprintf("done after the move (B first: %v)", bFirst), done, idB)
	}

	// A refresh shows A without a marker and B with one.
	a = h.mustRead(a)
	b = h.mustRead(b)
	eq(t, "A is_default_bucket after read", h.attr(a, "is_default_bucket"), false)
	eq(t, "B is_default_bucket after read", h.attr(b, "is_default_bucket"), true)
}

func TestReadReportsAMarkerThatMovedOutsideTerraform(t *testing.T) {
	f, c := newFakeMarkerBoard(t)
	h := newHarness(t, NewKanbanBucketResource(), c)
	st := h.mustCreate(bucketPlan(h, "A", map[string]any{"is_default_bucket": true, "is_done_bucket": true}))

	f.mu.Lock()
	f.view.DefaultBucketID = doingBucket // someone changes the view in the web UI
	f.mu.Unlock()

	st = h.mustRead(st)
	eq(t, "is_default_bucket after the outside change", h.attr(st, "is_default_bucket"), false)
	eq(t, "is_done_bucket is untouched", h.attr(st, "is_done_bucket"), true)

	// The next apply (the plan wants true again) puts it back.
	plan := bucketPlan(h, "A", map[string]any{"is_default_bucket": true, "is_done_bucket": true})
	st = h.mustUpdate(withState(plan, st), st)
	def, _ := f.markers()
	eq(t, "default after apply", def, h.attr(st, "bucket_id"))
}

func TestUnmarkedBucketsDoNotCostAViewRead(t *testing.T) {
	f, c := newFakeMarkerBoard(t)
	h := newHarness(t, NewKanbanBucketResource(), c)
	// State as the previous release wrote it: the markers are null.
	st := h.object(map[string]any{
		"id": "7/21/" + strconv.Itoa(doingBucket), "project_id": boardProject, "view_id": boardView,
		"bucket_id": doingBucket, "title": "Doing", "limit": 0, "position": doingBucket,
	})
	st = h.mustRead(st)
	if reads, _ := f.viewRequests(); reads != 0 {
		t.Errorf("read of an unmarked bucket made %d view reads", reads)
	}
	if h.attr(st, "is_default_bucket") != nil || h.attr(st, "is_done_bucket") != nil {
		t.Error("markers of an old state must stay null")
	}
}

// Two buckets applied at the same time (Terraform runs independent resources
// in parallel) each read and write the whole view; without a lock the second
// write puts back the first bucket's old value.
func TestParallelMarkersDoNotLoseUpdates(t *testing.T) {
	f, c := newFakeMarkerBoard(t)
	f.getViewDelay = 30 * time.Millisecond
	hDef := newHarness(t, NewKanbanBucketResource(), c)
	hDone := newHarness(t, NewKanbanBucketResource(), c)

	var wg sync.WaitGroup
	var stDef, stDone tftypes.Value
	wg.Add(2)
	go func() {
		defer wg.Done()
		stDef, _ = hDef.create(bucketPlan(hDef, "Backlog", map[string]any{"is_default_bucket": true}))
	}()
	go func() {
		defer wg.Done()
		stDone, _ = hDone.create(bucketPlan(hDone, "Finished", map[string]any{"is_done_bucket": true}))
	}()
	wg.Wait()

	def, done := f.markers()
	eq(t, "default", def, hDef.attr(stDef, "bucket_id"))
	eq(t, "done", done, hDone.attr(stDone, "bucket_id"))
}

// Terraform creates the buckets of a view in parallel. The first one deletes
// Vikunja's default buckets (delete_default_buckets) while another one marks
// itself as the done bucket. The marker write reads the view and posts it
// back; if the deletion lands in between, the post puts the deleted bucket's
// id back as default_bucket_id, which Vikunja rejects (the fake answers 400
// like Vikunja's resolveBucketID). The view must never end up pointing at a
// deleted bucket and both operations must succeed.
//
// The marker write is started directly (setViewMarkers is all that the
// marked bucket's Create does after its own request) and held inside its read
// by getViewDelay; the first bucket's Create starts once that read arrived.
// The client sends one write at a time, so going through two Creates would
// not let the test choose which of the two is ahead.
func TestDefaultBucketDeletionDoesNotRaceWithAMarkerWrite(t *testing.T) {
	f, c := newFakeMarkerBoard(t)
	f.getViewDelay = 200 * time.Millisecond
	// What the view resource notes after it created the view.
	rememberDefaultBuckets(c, boardProject, boardView, []int64{todoBucket, doingBucket, doneBucket})
	hFirst := newHarness(t, NewKanbanBucketResource(), c)
	const markedBucket = 999 // the marked bucket exists already
	f.buckets[markedBucket] = "Finished"

	var wg sync.WaitGroup
	var errMark error
	var errFirst string
	wg.Add(2)
	go func() {
		defer wg.Done()
		errMark = setViewMarkers(t.Context(), c, boardProject, boardView, markedBucket, false, true)
	}()
	go func() {
		defer wg.Done()
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
			if reads, _ := f.viewRequestsLocked(); reads > 0 {
				break
			}
		}
		_, errFirst = hFirst.create(bucketPlan(hFirst, "Review", nil))
	}()
	wg.Wait()

	if errMark != nil || errFirst != "" {
		t.Fatalf("errors: marker write %v, create of the first bucket %q", errMark, errFirst)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	titles := map[string]bool{}
	for _, title := range f.buckets {
		titles[title] = true
	}
	if len(f.buckets) != 2 || !titles["Finished"] || !titles["Review"] {
		t.Errorf("buckets = %v; want only the two declared ones", f.buckets)
	}
	for what, id := range map[string]int{"default_bucket_id": f.view.DefaultBucketID, "done_bucket_id": f.view.DoneBucketID} {
		if _, ok := f.buckets[id]; id != 0 && !ok {
			t.Errorf("the view's %s is %d, a deleted bucket", what, id)
		}
	}
	eq(t, "done_bucket_id of the view", f.view.DoneBucketID, markedBucket)
}

// Vikunja resets the view's setting when the marked bucket is deleted; the
// delete itself must succeed and a refresh of the view then reads null.
func TestDeletingTheMarkedBucketSucceedsAndVikunjaResetsTheView(t *testing.T) {
	f, c := newFakeMarkerBoard(t)
	h := newHarness(t, NewKanbanBucketResource(), c)
	st := h.mustCreate(bucketPlan(h, "A", map[string]any{"is_default_bucket": true, "is_done_bucket": true}))
	h.mustDelete(st)

	def, done := f.markers()
	eq(t, "default after delete", def, 0)
	eq(t, "done after delete", done, 0)

	var vm projectViewModel
	view, err := getProjectView(t.Context(), c, boardProject, boardView)
	if err != nil || view == nil {
		t.Fatalf("getProjectView = %v, %v", view, err)
	}
	vm.fromAPI(boardProject, view)
	if !vm.DefaultBucketID.IsNull() || !vm.DoneBucketID.IsNull() {
		t.Errorf("view after the delete = %+v; the reset ids must read back as null", vm)
	}
}

func TestMarkerFailureIsReportedAndTheBucketIsKept(t *testing.T) {
	f, c := newFakeMarkerBoard(t)
	h := newHarness(t, NewKanbanBucketResource(), c)
	f.rejectViewWrite = true
	st, errs := h.create(bucketPlan(h, "X", map[string]any{"is_done_bucket": true}))
	if !strings.Contains(errs, "done bucket") || !strings.Contains(errs, "400") {
		t.Errorf("error = %q; want it to name the done bucket and the status", errs)
	}
	// The bucket exists in Vikunja, so it is saved in the state (Terraform
	// taints it) instead of being orphaned.
	if st.IsNull() || h.attr(st, "bucket_id") == nil {
		t.Errorf("state after the failed marker = %v; want the created bucket", st)
	}
}

// withState turns a plan of an update into what Terraform plans: the computed
// attributes keep the values of the state (UseStateForUnknown).
func withState(plan, state tftypes.Value) tftypes.Value {
	var p, s map[string]tftypes.Value
	if err := plan.As(&p); err != nil {
		panic(err)
	}
	if err := state.As(&s); err != nil {
		panic(err)
	}
	for _, k := range []string{"id", "bucket_id", "position"} {
		p[k] = s[k]
	}
	return tftypes.NewValue(plan.Type(), p)
}

func TestBucketMarkerSchema(t *testing.T) {
	h := newHarness(t, NewKanbanBucketResource(), nil)
	for _, name := range []string{"is_default_bucket", "is_done_bucket"} {
		a, ok := h.schema.Attributes[name]
		if !ok {
			t.Fatalf("vikunja_kanban_bucket has no %s", name)
		}
		// Optional only: no default and not computed, so that an existing
		// state (null) and an unset config plan no change.
		if !a.IsOptional() || a.IsComputed() || a.IsRequired() {
			t.Errorf("%s: optional=%v computed=%v required=%v; want optional only", name, a.IsOptional(), a.IsComputed(), a.IsRequired())
		}
		if strings.TrimSpace(a.GetDescription()) == "" {
			t.Errorf("%s has no description", name)
		}
	}
}

func TestViewBucketIDDescriptionsNameTheMarkers(t *testing.T) {
	h := newHarness(t, NewProjectViewResource(), nil)
	for name, marker := range map[string]string{"default_bucket_id": "is_default_bucket", "done_bucket_id": "is_done_bucket"} {
		d := h.schema.Attributes[name].GetDescription()
		if strings.Contains(d, "Set by Vikunja") || !strings.Contains(d, marker) {
			t.Errorf("%s description = %q; want it to name %s and not say \"Set by Vikunja\"", name, d, marker)
		}
	}
}
