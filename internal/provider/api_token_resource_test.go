package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/byteford-house/terraform-provider-vikunja/internal/client"
)

// fakeTokenAPI is a small Vikunja that knows several users with passwords and
// keeps the API tokens of each of them: GET and PUT /tokens, DELETE
// /tokens/{id}, all for the user a JWT was issued to. A failed login answers
// with a message that repeats the password and a JWT.
type fakeTokenAPI struct {
	mu        sync.Mutex
	passwords map[string]string
	tokens    map[string]map[int]map[string]any // user -> token id -> token
	nextID    int
	requests  []string
	// logins counts the successful logins per user.
	logins map[string]int
}

func jwtOf(user string) string { return "eyJhbGciOi." + user + ".c2ln" }

func newFakeTokenAPI(t *testing.T) (*fakeTokenAPI, *client.ClientWithResponses) {
	t.Helper()
	f := &fakeTokenAPI{
		passwords: map[string]string{"admin": testPassword, "bot": "bot-secret-pw"},
		tokens:    map[string]map[int]map[string]any{},
		logins:    map[string]int{},
	}
	userOf := func(r *http.Request) string {
		for user := range f.passwords {
			if r.Header.Get("Authorization") == "Bearer "+jwtOf(user) {
				return user
			}
		}
		return ""
	}
	mux := http.NewServeMux()
	const v1 = "/api/v1"
	mux.HandleFunc("POST "+v1+"/login", func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Username, Password string }
		_ = json.NewDecoder(r.Body).Decode(&in)
		if pw, ok := f.passwords[in.Username]; !ok || pw != in.Password {
			writeErr(w, 412, "Wrong username or password. got password "+in.Password+" token "+testJWT)
			return
		}
		f.logins[in.Username]++
		writeJSON(w, 200, map[string]string{"token": jwtOf(in.Username)})
	})
	mux.HandleFunc("GET "+v1+"/tokens", func(w http.ResponseWriter, r *http.Request) {
		user := userOf(r)
		if user == "" {
			writeErr(w, 401, "missing or invalid jwt")
			return
		}
		ids := []int{}
		for id := range f.tokens[user] {
			ids = append(ids, id)
		}
		sort.Ints(ids)
		page, _ := strconv.Atoi(r.URL.Query().Get("page"))
		from, to := min((page-1)*2, len(ids)), min(page*2, len(ids))
		all := []map[string]any{}
		for _, id := range ids[from:to] {
			listed := map[string]any{}
			for k, v := range f.tokens[user][id] {
				if k != "token" { // only visible after creation
					listed[k] = v
				}
			}
			all = append(all, listed)
		}
		w.Header().Set("x-pagination-total-pages", strconv.Itoa((len(ids)+1)/2))
		writeJSON(w, 200, all)
	})
	mux.HandleFunc("PUT "+v1+"/tokens", func(w http.ResponseWriter, r *http.Request) {
		user := userOf(r)
		if user == "" {
			writeErr(w, 401, "missing or invalid jwt")
			return
		}
		in := map[string]any{}
		_ = json.NewDecoder(r.Body).Decode(&in)
		if in["title"] == nil || in["title"] == "" || in["expires_at"] == nil || in["expires_at"] == "" {
			// Vikunja validates both as required and answers 412 "Invalid Data".
			writeErr(w, 412, "Invalid Data")
			return
		}
		f.nextID++
		in["id"] = f.nextID
		in["token"] = fmt.Sprintf("tk_%s_%d_value", user, f.nextID)
		if f.tokens[user] == nil {
			f.tokens[user] = map[int]map[string]any{}
		}
		f.tokens[user][f.nextID] = in
		writeJSON(w, 201, in)
	})
	mux.HandleFunc("DELETE "+v1+"/tokens/{id}", func(w http.ResponseWriter, r *http.Request) {
		user := userOf(r)
		id, _ := strconv.Atoi(r.PathValue("id"))
		if _, ok := f.tokens[user][id]; !ok {
			writeErr(w, 404, "token not found")
			return
		}
		delete(f.tokens[user], id)
		writeJSON(w, 200, map[string]string{"message": "ok"})
	})

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.requests = append(f.requests, r.Method+" "+r.URL.Path)
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	resp := configure(t, sp(srv.URL), sp("admin"), sp(testPassword))
	if resp.Diagnostics.HasError() {
		t.Fatal(diagText(resp))
	}
	return f, resp.ResourceData.(*client.ClientWithResponses)
}

func tokenPlan(extra map[string]any) map[string]any {
	m := map[string]any{
		"username": "bot", "password": "bot-secret-pw", "title": "ci", "expires_at": "2030-01-02T03:04:05Z",
		"permissions": map[string][]string{"tasks": {"read_all", "update"}},
	}
	for k, v := range extra {
		m[k] = v
	}
	return m
}

func TestAPITokenLifecycle(t *testing.T) {
	f, c := newFakeTokenAPI(t)
	h := newHarness(t, NewAPITokenResource(), c)

	// Three tokens, so that the third is on page 2 of the list.
	h.mustCreate(h.object(tokenPlan(map[string]any{"title": "one"})))
	h.mustCreate(h.object(tokenPlan(map[string]any{"title": "two"})))
	state := h.mustCreate(h.object(tokenPlan(map[string]any{"expires_at": "2031-05-06T07:08:09Z"})))
	eq(t, "id", h.attr(state, "id"), 3)
	eq(t, "token", h.attr(state, "token"), "tk_bot_3_value")

	// The token is made for the user whose password was given, not for the
	// provider's user, and the API got what was configured.
	if len(f.tokens["admin"]) != 0 || len(f.tokens["bot"]) != 3 {
		t.Errorf("tokens: admin %d, bot %d; want 0 and 3", len(f.tokens["admin"]), len(f.tokens["bot"]))
	}
	sent := f.tokens["bot"][3]
	eq(t, "title sent", sent["title"], "ci")
	eq(t, "expires_at sent", sent["expires_at"], "2031-05-06T07:08:09Z")
	perms := sent["permissions"].(map[string]any)["tasks"].([]any)
	got := []string{fmt.Sprint(perms[0]), fmt.Sprint(perms[1])}
	sort.Strings(got)
	eq(t, "permissions sent", got, []string{"read_all", "update"})

	// A read finds the token on page 2 and changes nothing in the state (a
	// second plan shows no diff).
	read := h.mustRead(state)
	if !read.Equal(state) {
		t.Errorf("read changed the state:\n got  %v\n want %v", read, state)
	}
	eq(t, "token after read", h.attr(read, "token"), "tk_bot_3_value")
	eq(t, "password after read", h.attr(read, "password"), "bot-secret-pw")

	// Delete removes the token of that user only; a second delete is no error.
	h.mustDelete(state)
	if _, ok := f.tokens["bot"][3]; ok || len(f.tokens["bot"]) != 2 {
		t.Errorf("tokens of bot after delete: %v", f.tokens["bot"])
	}
	h.mustDelete(state)
	gone, errs := h.read(state)
	if errs != "" || !gone.IsNull() {
		t.Errorf("read of a deleted token = %v, %q; want the resource removed", gone, errs)
	}
	if _, errs := h.update(state, state); !strings.Contains(errs, "cannot be updated") {
		t.Errorf("update must refuse, got %q", errs)
	}
}

// Vikunja refuses a token without an expiry (HTTP 412), so the schema requires it.
func TestAPITokenRequiresAnExpiry(t *testing.T) {
	_, c := newFakeTokenAPI(t)
	h := newHarness(t, NewAPITokenResource(), c)
	if !h.schema.Attributes["expires_at"].IsRequired() {
		t.Error("expires_at must be required")
	}
}

// Create, read and delete each log in as the token's user.
func TestAPITokenLogsInAsTheUser(t *testing.T) {
	f, c := newFakeTokenAPI(t)
	h := newHarness(t, NewAPITokenResource(), c)
	state := h.mustCreate(h.object(tokenPlan(nil)))
	h.mustRead(state)
	h.mustDelete(state)
	eq(t, "logins of bot", f.logins["bot"], 3)
	eq(t, "logins of admin (the provider's own)", f.logins["admin"], 1)
}

func TestAPITokenWrongPasswordLeaksNothing(t *testing.T) {
	f, c := newFakeTokenAPI(t)
	h := newHarness(t, NewAPITokenResource(), c)
	good := h.mustCreate(h.object(tokenPlan(nil)))

	bad := tokenPlan(map[string]any{"password": "not-the-password"})
	_, createErrs := h.create(h.object(bad))
	badState := h.object(tokenPlan(map[string]any{"id": 1, "token": "tk_bot_1_value", "password": "not-the-password"}))
	_, readErrs := h.read(badState)
	deleteErrs := h.delete(badState)
	for what, errs := range map[string]string{"create": createErrs, "read": readErrs, "delete": deleteErrs} {
		if !strings.Contains(errs, "could not log in as user") || !strings.Contains(errs, "HTTP 412") {
			t.Errorf("%s error = %q", what, errs)
		}
		for _, secret := range []string{"not-the-password", "bot-secret-pw", testJWT, "eyJ", "tk_bot_1_value"} {
			if strings.Contains(errs, secret) {
				t.Errorf("%s error contains %q: %s", what, secret, errs)
			}
		}
	}
	if len(f.tokens["bot"]) != 1 {
		t.Errorf("a failed login changed the tokens: %v", f.tokens["bot"])
	}
	_ = good
}

func TestAPITokenRejectedByTheAPI(t *testing.T) {
	_, c := newFakeTokenAPI(t)
	h := newHarness(t, NewAPITokenResource(), c)
	_, errs := h.create(h.object(tokenPlan(map[string]any{"title": ""})))
	if !strings.Contains(errs, "Creating API token failed") || !strings.Contains(errs, "HTTP 412") {
		t.Errorf("create error = %q", errs)
	}
}

func TestAPITokenExpiresAtMustBeRFC3339(t *testing.T) {
	ctx := context.Background()
	_, c := newFakeTokenAPI(t)
	h := newHarness(t, NewAPITokenResource(), c)
	a := h.schema.Attributes["expires_at"].(schema.StringAttribute)
	for in, valid := range map[string]bool{"2030-01-02T03:04:05Z": true, "2030-01-02T03:04:05+02:00": true, "2030-01-02": false, "tomorrow": false, "": false} {
		var resp validator.StringResponse
		for _, v := range a.Validators {
			v.ValidateString(ctx, validator.StringRequest{ConfigValue: types.StringValue(in)}, &resp)
		}
		if resp.Diagnostics.HasError() == valid {
			t.Errorf("expires_at %q: valid = %v, diagnostics %v", in, valid, resp.Diagnostics)
		}
	}
}
