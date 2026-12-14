package provider

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/byteford-house/terraform-provider-vikunja/internal/client"
)

// Unit tests for the models of vikunja_project_view, vikunja_kanban_bucket
// and vikunja_label; no Vikunja instance needed.

func TestParseImportIDs(t *testing.T) {
	good := map[string][]int64{"12/34": {12, 34}, "1/2/3": {1, 2, 3}}
	for in, want := range good {
		got, err := parseImportIDs(in, len(want))
		if err != nil || len(got) != len(want) {
			t.Fatalf("parseImportIDs(%q) = %v, %v", in, got, err)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Errorf("parseImportIDs(%q)[%d] = %d, want %d", in, i, got[i], want[i])
			}
		}
	}
	for _, in := range []string{"", "12", "12/", "/12", "a/b", "1/2/3", "0/1", "-1/2", "1//2", "1/2 "} {
		if got, err := parseImportIDs(in, 2); err == nil {
			t.Errorf("parseImportIDs(%q, 2) = %v, want an error", in, got)
		}
	}
	if got, err := parseImportIDs("1/2", 3); err == nil {
		t.Errorf("two ids for three wanted = %v, want an error", got)
	}
	if idString(1, 22, 333) != "1/22/333" {
		t.Errorf("idString = %q", idString(1, 22, 333))
	}
}

func TestPositionRoundTrip(t *testing.T) {
	// The generated client decodes numbers as float32; 1.1 must not come
	// back as 1.100000023841858, or the plan would differ from the state.
	f := float32(1.1)
	if got := fromFloat32(&f).ValueFloat64(); got != 1.1 {
		t.Errorf("fromFloat32(1.1) = %v", got)
	}
	if !fromFloat32(nil).IsNull() {
		t.Error("a missing position should be null")
	}
	if toFloat32(types.Float64Null()) != nil || toFloat32(types.Float64Unknown()) != nil {
		t.Error("a null or unknown position must be left out of the request")
	}
	if got := toFloat32(types.Float64Value(1.1)); got == nil || *got != float32(1.1) {
		t.Errorf("toFloat32(1.1) = %v", got)
	}
}

func TestProjectViewModelRoundTrip(t *testing.T) {
	kind := client.ModelsProjectViewViewKind("kanban")
	pos := float32(400)
	var m projectViewModel
	m.fromAPI(7, &client.ModelsProjectView{
		Id: ip(21), Title: sp("Board"), ViewKind: &kind, Position: &pos,
		Filter:          &client.ModelsTaskCollection{Filter: sp("done = false")},
		DefaultBucketId: ip(30), DoneBucketId: ip(32),
	})
	if m.ID.ValueString() != "7/21" || m.ProjectID.ValueInt64() != 7 || m.ViewID.ValueInt64() != 21 ||
		m.Title.ValueString() != "Board" || m.ViewKind.ValueString() != "kanban" ||
		m.Filter.ValueString() != "done = false" || m.Position.ValueFloat64() != 400 ||
		m.DefaultBucketID.ValueInt64() != 30 || m.DoneBucketID.ValueInt64() != 32 {
		t.Fatalf("fromAPI = %+v", m)
	}
	body := m.toAPI()
	if *body.Title != "Board" || string(*body.ViewKind) != "kanban" || *body.Filter.Filter != "done = false" ||
		*body.Position != 400 || *body.DefaultBucketId != 30 || *body.DoneBucketId != 32 {
		t.Errorf("toAPI = %+v", body)
	}
}

func TestProjectViewModelUnsetValues(t *testing.T) {
	kind := client.ModelsProjectViewViewKind("list")
	var m projectViewModel
	m.fromAPI(7, &client.ModelsProjectView{Id: ip(21), Title: sp("List"), ViewKind: &kind, DefaultBucketId: ip(0), DoneBucketId: ip(0)})
	if !m.DefaultBucketID.IsNull() || !m.DoneBucketID.IsNull() {
		t.Error("bucket id 0 (none) should be null")
	}
	if m.Filter != types.StringValue("") {
		t.Errorf("a view without filter should have an empty filter, got %v", m.Filter)
	}
	body := m.toAPI()
	if body.Filter != nil || body.DefaultBucketId != nil || body.DoneBucketId != nil {
		t.Errorf("empty filter and no bucket ids must be left out, got %+v", body)
	}
}

func TestKanbanBucketModelRoundTrip(t *testing.T) {
	pos := float32(131072)
	var m kanbanBucketModel
	m.fromAPI(7, 21, &client.ModelsBucket{Id: ip(40), Title: sp("Review"), Limit: ip(5), Position: &pos})
	if m.ID.ValueString() != "7/21/40" || m.ProjectID.ValueInt64() != 7 || m.ViewID.ValueInt64() != 21 ||
		m.BucketID.ValueInt64() != 40 || m.Title.ValueString() != "Review" || m.Limit.ValueInt64() != 5 ||
		m.Position.ValueFloat64() != 131072 {
		t.Fatalf("fromAPI = %+v", m)
	}
	body := m.toAPI()
	if *body.Title != "Review" || *body.Limit != 5 || *body.Position != 131072 {
		t.Errorf("toAPI = %+v", body)
	}
	m.Position = types.Float64Unknown()
	if m.toAPI().Position != nil {
		t.Error("an unknown position must be left out so that Vikunja picks one")
	}
}

func TestLabelModelRoundTrip(t *testing.T) {
	var m labelModel
	m.fromAPI(&client.ModelsLabel{Id: ip(3), Title: sp("urgent"), Description: sp("do it now"), HexColor: sp("ff0000")})
	if m.ID.ValueInt64() != 3 || m.Title.ValueString() != "urgent" || m.Description.ValueString() != "do it now" || m.HexColor.ValueString() != "ff0000" {
		t.Fatalf("fromAPI = %+v", m)
	}
	body := m.toAPI()
	if *body.Title != "urgent" || *body.Description != "do it now" || *body.HexColor != "ff0000" {
		t.Errorf("toAPI = %+v", body)
	}
	m.fromAPI(&client.ModelsLabel{Id: ip(3), Title: sp("urgent")})
	if m.Description != types.StringValue("") || m.HexColor != types.StringValue("") {
		t.Errorf("unset strings should be empty, got %+v", m)
	}
}

// boardServer fakes the read endpoints the resources use: the buckets of
// view 21 in project 7 (ids 40 and 41), a label 3 and a view 21.
func boardServer(t *testing.T) *client.ClientWithResponses {
	t.Helper()
	srv := fakeVikunja(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/projects/7/views/21/buckets":
			_, _ = w.Write([]byte(`[{"id": 40, "title": "To-Do"}, {"id": 41, "title": "Doing"}]`))
		case "/api/v1/projects/7/views/21":
			_, _ = w.Write([]byte(`{"id": 21, "title": "Board", "view_kind": "kanban"}`))
		case "/api/v1/labels/3":
			_, _ = w.Write([]byte(`{"id": 3, "title": "urgent"}`))
		case "/api/v1/projects/7/views/22/buckets", "/api/v1/projects/7/views/22":
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"code": 4000, "message": "not found"}`))
		default:
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"message": "unexpected request ` + r.Method + " " + r.URL.Path + `"}`))
		}
	})
	resp := configure(t, sp(srv.URL), sp("admin"), sp(testPassword))
	if resp.Diagnostics.HasError() {
		t.Fatal(diagText(resp))
	}
	return resp.ResourceData.(*client.ClientWithResponses)
}

func TestGetBucketFiltersTheList(t *testing.T) {
	c, ctx := boardServer(t), context.Background()
	b, err := getBucket(ctx, c, 7, 21, 41)
	if err != nil || b == nil || *b.Title != "Doing" {
		t.Errorf("getBucket(41) = %v, %v; want the Doing bucket", b, err)
	}
	if b, err := getBucket(ctx, c, 7, 21, 99); b != nil || err != nil {
		t.Errorf("getBucket(missing id) = %v, %v; want nil, nil", b, err)
	}
	if b, err := getBucket(ctx, c, 7, 22, 40); b != nil || err != nil {
		t.Errorf("getBucket(missing view) = %v, %v; want nil, nil", b, err)
	}
	// A server error is an error, not "gone": Read must not drop the resource.
	if _, err := getBucket(ctx, c, 8, 21, 40); err == nil || !strings.Contains(err.Error(), "500") {
		t.Errorf("getBucket(server error) err = %v, want one that carries the status", err)
	}
}

func TestGetProjectViewAndLabelNotFound(t *testing.T) {
	c, ctx := boardServer(t), context.Background()
	if v, err := getProjectView(ctx, c, 7, 21); err != nil || v == nil || *v.Title != "Board" {
		t.Errorf("getProjectView(21) = %v, %v", v, err)
	}
	if v, err := getProjectView(ctx, c, 7, 22); v != nil || err != nil {
		t.Errorf("getProjectView(missing) = %v, %v; want nil, nil", v, err)
	}
	if l, err := getLabel(ctx, c, 3); err != nil || l == nil || *l.Title != "urgent" {
		t.Errorf("getLabel(3) = %v, %v", l, err)
	}
	if _, err := getLabel(ctx, c, 5); err == nil {
		t.Error("getLabel(server error) should be an error")
	}
}

// TestGetLabelForbidden: Vikunja v2.8.0 answers 403 for a label id that does
// not exist, and also for a credential that may not see it. Only the first is
// "gone"; GET /labels (the user's own labels) tells them apart.
func TestGetLabelForbidden(t *testing.T) {
	forbidden := func(w http.ResponseWriter) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"code": 11, "message": "You don't have the permission to see this"}`))
	}
	tests := []struct {
		name     string
		list     func(w http.ResponseWriter)
		wantNil  bool
		wantErr  bool
		wantText string
	}{
		{"absent from the list is gone", func(w http.ResponseWriter) { _, _ = w.Write([]byte(`[{"id": 3, "title": "urgent"}]`)) }, true, false, ""},
		{"listed is a permission error, not gone", func(w http.ResponseWriter) { _, _ = w.Write([]byte(`[{"id": 3}, {"id": 5}]`)) }, true, true, "403"},
		{"403 on the list is an error", forbidden, true, true, "listing labels"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := fakeVikunja(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/api/v1/labels/5":
					forbidden(w)
				case "/api/v1/labels":
					tt.list(w)
				default:
					w.WriteHeader(http.StatusInternalServerError)
				}
			})
			resp := configure(t, sp(srv.URL), sp("admin"), sp(testPassword))
			if resp.Diagnostics.HasError() {
				t.Fatal(diagText(resp))
			}
			c := resp.ResourceData.(*client.ClientWithResponses)
			l, err := getLabel(context.Background(), c, 5)
			if tt.wantErr != (err != nil) || (err != nil && !strings.Contains(err.Error(), tt.wantText)) {
				t.Fatalf("getLabel err = %v, want error=%v containing %q", err, tt.wantErr, tt.wantText)
			}
			if tt.wantNil && l != nil {
				t.Errorf("getLabel = %+v, want nil", l)
			}
		})
	}
}
