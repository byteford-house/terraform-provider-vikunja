package provider

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/byteford-house/terraform-provider-vikunja/internal/client"
)

func sp(s string) *string { return &s }
func ip(i int) *int       { return &i }

func TestProjectModelRoundTrip(t *testing.T) {
	var m projectModel
	m.fromAPI(&client.ModelsProject{Id: ip(5), Title: sp("T"), Description: sp("D"), Identifier: sp("TT"), HexColor: sp("ff0000"), ParentProjectId: ip(3)})
	if m.ID.ValueInt64() != 5 || m.ParentProjectID.ValueInt64() != 3 || m.HexColor.ValueString() != "ff0000" {
		t.Fatalf("fromAPI = %+v", m)
	}
	body := m.toAPI()
	if *body.Title != "T" || *body.Description != "D" || *body.Identifier != "TT" || *body.HexColor != "ff0000" || *body.ParentProjectId != 3 {
		t.Errorf("toAPI = %+v", body)
	}
}

func TestProjectModelUnsetValues(t *testing.T) {
	var m projectModel
	m.fromAPI(&client.ModelsProject{Id: ip(5), Title: sp("T"), ParentProjectId: ip(0)})
	if !m.ParentProjectID.IsNull() {
		t.Error("parent_project_id 0 should be null")
	}
	if m.Description != types.StringValue("") || m.HexColor != types.StringValue("") || m.Identifier != types.StringValue("") {
		t.Errorf("unset strings should be empty, got %+v", m)
	}
	// Removing the parent from the configuration must move the project to the top.
	if body := m.toAPI(); body.ParentProjectId == nil || *body.ParentProjectId != 0 {
		t.Errorf("a null parent must be sent as 0, got %v", body.ParentProjectId)
	}
}

func TestIsTrashed(t *testing.T) {
	for in, want := range map[string]bool{
		"":                     false,
		"0001-01-01T00:00:00Z": false,
		"2026-12-14T10:00:00Z": true,
	} {
		var p client.ModelsProject
		if in != "" {
			p.DeletedAt = sp(in)
		}
		if got := isTrashed(&p); got != want {
			t.Errorf("isTrashed(%q) = %v, want %v", in, got, want)
		}
	}
	if isTrashed(&client.ModelsProject{}) {
		t.Error("a project without deleted_at is not trashed")
	}
}

func TestProjectResourceSchemaValidatesHexColor(t *testing.T) {
	for in, want := range map[string]bool{"": true, "ff0000": true, "AbCdEf": true, "#ff0000": false, "fff": false, "gggggg": false} {
		if got := hexColorRE.MatchString(in); got != want {
			t.Errorf("hexColorRE(%q) = %v, want %v", in, got, want)
		}
	}
}

// projectsServer is a minimal fake of GET /projects and GET /projects/{id}.
func projectsServer(t *testing.T, projects []client.ModelsProject) *client.ClientWithResponses {
	t.Helper()
	srv := fakeVikunja(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/api/v1/projects" {
			// Two projects per page, so the tests exercise pagination.
			page, _ := strconv.Atoi(r.URL.Query().Get("page"))
			if page < 1 {
				page = 1
			}
			from, to := (page-1)*2, page*2
			if from > len(projects) {
				from = len(projects)
			}
			if to > len(projects) {
				to = len(projects)
			}
			w.Header().Set("x-pagination-total-pages", strconv.Itoa((len(projects)+1)/2))
			var parts []string
			for _, p := range projects[from:to] {
				parts = append(parts, fmt.Sprintf(`{"id": %d, "title": %q, "deleted_at": %q}`, *p.Id, *p.Title, deref(p.DeletedAt)))
			}
			_, _ = w.Write([]byte("[" + strings.Join(parts, ",") + "]"))
			return
		}
		switch r.URL.Path {
		case "/api/v1/projects/8": // moved to the trash by DELETE
			_, _ = w.Write([]byte(`{"id": 8, "title": "trashed", "deleted_at": "2026-12-14T10:00:00Z"}`))
			return
		case "/api/v1/projects/9":
			_, _ = w.Write([]byte(`{"id": 9, "title": "alive", "deleted_at": "0001-01-01T00:00:00Z"}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"code": 3001, "message": "This project does not exist."}`))
	})
	resp := configure(t, sp(srv.URL), sp("admin"), sp(testPassword))
	if resp.Diagnostics.HasError() {
		t.Fatal(diagText(resp))
	}
	return resp.ResourceData.(*client.ClientWithResponses)
}

func TestFindByTitle(t *testing.T) {
	c := projectsServer(t, []client.ModelsProject{
		{Id: ip(1), Title: sp("Inbox")},
		{Id: ip(2), Title: sp("Home lab")},
		{Id: ip(3), Title: sp("Home lab 2")},                                  // search is a substring match; we want exact
		{Id: ip(4), Title: sp("Gone"), DeletedAt: sp("2026-12-14T10:00:00Z")}, // trashed
		{Id: ip(5), Title: sp("Dup")},
		{Id: ip(6), Title: sp("Dup")},
	})
	ctx := context.Background()

	got, err := findByTitle(ctx, c, "Home lab")
	if err != nil || len(got) != 1 || *got[0].Id != 2 {
		t.Errorf("findByTitle(Home lab) = %v, %v; want only project 2", got, err)
	}
	got, err = findByTitle(ctx, c, "Dup") // on page 3: pagination works
	if err != nil || len(got) != 2 {
		t.Errorf("findByTitle(Dup) = %v, %v; want 2 matches", got, err)
	}
	if got, _ = findByTitle(ctx, c, "Gone"); len(got) != 0 {
		t.Errorf("a trashed project must not be found, got %v", got)
	}
	if got, _ = findByTitle(ctx, c, "nope"); len(got) != 0 {
		t.Errorf("findByTitle(nope) = %v, want none", got)
	}
}

func TestGetProjectNotFound(t *testing.T) {
	c := projectsServer(t, nil)
	p, err := getProject(context.Background(), c, 99)
	if p != nil || err != nil {
		t.Errorf("getProject(missing) = %v, %v; want nil, nil", p, err)
	}
}

func TestGetProjectTrashedIsGone(t *testing.T) {
	c := projectsServer(t, nil)
	if p, err := getProject(context.Background(), c, 8); p != nil || err != nil {
		t.Errorf("getProject(trashed) = %v, %v; want nil, nil", p, err)
	}
	if p, err := getProject(context.Background(), c, 9); err != nil || p == nil || *p.Id != 9 {
		t.Errorf("getProject(alive) = %v, %v; want project 9", p, err)
	}
}
