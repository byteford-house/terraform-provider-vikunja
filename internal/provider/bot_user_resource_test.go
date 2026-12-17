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

// fakeBotAPI is a small Vikunja v2 with the bot routes (/user/bots, /tokens),
// kept to what the provider relies on:
//   - only a logged-in user (the JWT of the login below) may call them; an API
//     token ("tk_...") gets 401, as on the real server,
//   - bots and tokens of other owners are invisible: lists show only the
//     caller's, and a bot of someone else answers 403,
//   - bodies are strict: a field the route does not know is a 422,
//   - lists carry two items per page whatever per_page says,
//   - POST /user/bots needs the "bot-" prefix, and a bot with no name gets its
//     user name as name.
type fakeBotAPI struct {
	mu   sync.Mutex
	bots map[int]*fakeBot
	// tokens by id; a token belongs to the bot named by Owner.
	tokens   map[int]*fakeBotToken
	nextID   int
	requests []string
	// auth is the Authorization header of every v2 request.
	auth []string
	logs int

	// missingIs403 makes GET /user/bots/{id} answer 403 instead of 404 for a
	// bot that does not exist.
	missingIs403 bool
	// forbidReads makes GET /user/bots/{id} answer 403 for every bot, the
	// caller's own included (the list still shows them).
	forbidReads bool
	// forbidTokenList makes GET /tokens?owner_id= answer 403 for every bot.
	forbidTokenList bool
	// echoSecrets makes a rejected POST /user/bots answer with a message that
	// repeats a JWT and an API token.
	echoSecrets bool
	// noTotalPages leaves total_pages out of every list.
	noTotalPages bool

	lastCreateBody map[string]any
	lastUpdateBody map[string]any
	lastTokenBody  map[string]any
}

type fakeBot struct {
	ID       int
	Username string
	Name     string
	Status   int
	Owner    int
}

type fakeBotToken struct {
	ID        int
	Title     string
	Owner     int // the bot
	Value     string
	Perms     any
	ExpiresAt string
}

const (
	fakeOwnerID = 1000
	fakeOtherID = 2000

	// What a rejected request echoes back in the worst case: values shaped like
	// a JWT and like an API token.
	echoedJWT      = "eyJhbGciOi.eyJzdWIiOjF9.c2lnbmF0dXJl"
	echoedAPIToken = "tk_0123456789abcdef0123456789abcdef01234567"
)

func (f *fakeBotAPI) botJSON(b *fakeBot) map[string]any {
	return map[string]any{"id": b.ID, "username": b.Username, "name": b.Name, "status": b.Status, "bot_owner_id": b.Owner, "email": ""}
}

func problem(w http.ResponseWriter, status int, title, detail string) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"title": title, "status": status, "detail": detail})
}

// strict decodes the body into a map and refuses fields outside allowed.
func strict(w http.ResponseWriter, r *http.Request, allowed ...string) (map[string]any, bool) {
	in := map[string]any{}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		problem(w, 400, "Bad Request", "invalid JSON")
		return nil, false
	}
	for k := range in {
		ok := false
		for _, a := range allowed {
			ok = ok || a == k
		}
		if !ok {
			problem(w, 422, "Unprocessable Entity", "unexpected property "+k)
			return nil, false
		}
	}
	return in, true
}

// paged answers a list with two items per page.
func (f *fakeBotAPI) paged(w http.ResponseWriter, r *http.Request, items []map[string]any) {
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	if page < 1 {
		page = 1
	}
	from, to := min((page-1)*2, len(items)), min(page*2, len(items))
	out := map[string]any{"items": items[from:to], "page": page, "per_page": 2, "total": len(items)}
	if !f.noTotalPages {
		out["total_pages"] = (len(items) + 1) / 2
	}
	writeJSON(w, 200, out)
}

func newFakeBotAPI(t *testing.T) (*fakeBotAPI, *client.ClientWithResponses) {
	t.Helper()
	f, srv := startFakeBotAPI(t)
	resp := configure(t, sp(srv.URL), sp("admin"), sp(testPassword))
	if resp.Diagnostics.HasError() {
		t.Fatal(diagText(resp))
	}
	return f, resp.ResourceData.(*client.ClientWithResponses)
}

func startFakeBotAPI(t *testing.T) (*fakeBotAPI, *httptest.Server) {
	t.Helper()
	f := &fakeBotAPI{bots: map[int]*fakeBot{}, tokens: map[int]*fakeBotToken{}}
	mux := http.NewServeMux()
	const v2 = "/api/v2"
	idOf := func(r *http.Request, name string) int { n, _ := strconv.Atoi(r.PathValue(name)); return n }

	mux.HandleFunc("POST /api/v1/login", func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Username, Password string }
		_ = json.NewDecoder(r.Body).Decode(&in)
		f.logs++
		if in.Username != "admin" || in.Password != testPassword {
			writeErr(w, 412, "Wrong username or password. got password "+in.Password+" token "+testJWT)
			return
		}
		writeJSON(w, 200, map[string]string{"token": testJWT})
	})

	mux.HandleFunc("GET "+v2+"/user/bots", func(w http.ResponseWriter, r *http.Request) {
		items := []map[string]any{}
		for _, id := range f.sortedBotIDs() {
			if b := f.bots[id]; b.Owner == fakeOwnerID {
				items = append(items, f.botJSON(b))
			}
		}
		f.paged(w, r, items)
	})
	mux.HandleFunc("POST "+v2+"/user/bots", func(w http.ResponseWriter, r *http.Request) {
		in, ok := strict(w, r, "username", "name")
		if !ok {
			return
		}
		f.lastCreateBody = in
		username, _ := in["username"].(string)
		name, _ := in["name"].(string)
		if f.echoSecrets {
			problem(w, 422, "Unprocessable Entity", "nope, got token "+echoedJWT+" and "+echoedAPIToken)
			return
		}
		if !strings.HasPrefix(username, "bot-") {
			problem(w, 422, "Unprocessable Entity", "the username must start with the 'bot-' prefix")
			return
		}
		for _, b := range f.bots {
			if b.Username == username {
				problem(w, 409, "Conflict", "a user with this username exists")
				return
			}
		}
		if name == "" {
			name = username
		}
		f.nextID++
		b := &fakeBot{ID: f.nextID, Username: username, Name: name, Owner: fakeOwnerID}
		f.bots[b.ID] = b
		writeJSON(w, 201, f.botJSON(b))
	})
	mux.HandleFunc("GET "+v2+"/user/bots/{bot}", func(w http.ResponseWriter, r *http.Request) {
		b := f.bots[idOf(r, "bot")]
		switch {
		case f.forbidReads, b == nil && f.missingIs403, b != nil && b.Owner != fakeOwnerID:
			problem(w, 403, "Forbidden", "you are not the owner of this bot")
		case b == nil:
			problem(w, 404, "Not Found", "the user does not exist")
		default:
			writeJSON(w, 200, f.botJSON(b))
		}
	})
	mux.HandleFunc("PUT "+v2+"/user/bots/{bot}", func(w http.ResponseWriter, r *http.Request) {
		in, ok := strict(w, r, "username", "name", "status")
		if !ok {
			return
		}
		f.lastUpdateBody = in
		b := f.bots[idOf(r, "bot")]
		if b == nil || b.Owner != fakeOwnerID {
			problem(w, 403, "Forbidden", "you are not the owner of this bot")
			return
		}
		status, has := in["status"].(float64)
		username, _ := in["username"].(string)
		if !has || !strings.HasPrefix(username, "bot-") {
			problem(w, 422, "Unprocessable Entity", "status is required and the username needs the bot- prefix")
			return
		}
		b.Username, b.Name, b.Status = username, fmt.Sprint(in["name"]), int(status)
		writeJSON(w, 200, f.botJSON(b))
	})
	mux.HandleFunc("DELETE "+v2+"/user/bots/{bot}", func(w http.ResponseWriter, r *http.Request) {
		id := idOf(r, "bot")
		b := f.bots[id]
		if b == nil {
			problem(w, 404, "Not Found", "the user does not exist")
			return
		}
		if b.Owner != fakeOwnerID {
			problem(w, 403, "Forbidden", "you are not the owner of this bot")
			return
		}
		delete(f.bots, id)
		for tid, tk := range f.tokens {
			if tk.Owner == id {
				delete(f.tokens, tid)
			}
		}
		w.WriteHeader(204)
	})

	tokenJSON := func(tk *fakeBotToken, withValue bool) map[string]any {
		m := map[string]any{"id": tk.ID, "title": tk.Title, "owner_id": tk.Owner, "expires_at": tk.ExpiresAt, "permissions": tk.Perms}
		if withValue {
			m["token"] = tk.Value
		}
		return m
	}
	ownedBot := func(id int) bool { b := f.bots[id]; return b != nil && b.Owner == fakeOwnerID }
	mux.HandleFunc("POST "+v2+"/tokens", func(w http.ResponseWriter, r *http.Request) {
		in, ok := strict(w, r, "title", "expires_at", "owner_id", "permissions")
		if !ok {
			return
		}
		f.lastTokenBody = in
		owner := int(func() float64 { v, _ := in["owner_id"].(float64); return v }())
		if in["title"] == "" || in["expires_at"] == "" {
			problem(w, 422, "Unprocessable Entity", "title and expires_at are required")
			return
		}
		if !ownedBot(owner) {
			problem(w, 403, "Forbidden", "you do not own this bot")
			return
		}
		f.nextID++
		tk := &fakeBotToken{ID: f.nextID, Title: fmt.Sprint(in["title"]), Owner: owner, Value: fmt.Sprintf("tk_%040x", f.nextID), Perms: in["permissions"], ExpiresAt: fmt.Sprint(in["expires_at"])}
		f.tokens[tk.ID] = tk
		writeJSON(w, 201, tokenJSON(tk, true))
	})
	mux.HandleFunc("GET "+v2+"/tokens", func(w http.ResponseWriter, r *http.Request) {
		owner := fakeOwnerID
		if q := r.URL.Query().Get("owner_id"); q != "" {
			owner, _ = strconv.Atoi(q)
			if f.forbidTokenList || !ownedBot(owner) {
				problem(w, 403, "Forbidden", "you do not own this bot")
				return
			}
		}
		ids := []int{}
		for id, tk := range f.tokens {
			if tk.Owner == owner {
				ids = append(ids, id)
			}
		}
		sort.Ints(ids)
		items := []map[string]any{}
		for _, id := range ids {
			items = append(items, tokenJSON(f.tokens[id], false)) // the value is never listed
		}
		f.paged(w, r, items)
	})
	mux.HandleFunc("DELETE "+v2+"/tokens/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := idOf(r, "id")
		tk := f.tokens[id]
		if tk == nil {
			problem(w, 404, "Not Found", "the token does not exist")
			return
		}
		if !ownedBot(tk.Owner) {
			problem(w, 403, "Forbidden", "not yours")
			return
		}
		delete(f.tokens, id)
		w.WriteHeader(204)
	})

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.requests = append(f.requests, r.Method+" "+r.URL.Path)
		if strings.HasPrefix(r.URL.Path, v2+"/") {
			f.auth = append(f.auth, r.Header.Get("Authorization"))
			// Only the login's JWT; an API token is not allowed here.
			if r.Header.Get("Authorization") != "Bearer "+testJWT {
				problem(w, 401, "Unauthorized", "missing or invalid jwt")
				return
			}
		}
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	return f, srv
}

func (f *fakeBotAPI) sortedBotIDs() []int {
	ids := []int{}
	for id := range f.bots {
		ids = append(ids, id)
	}
	sort.Ints(ids)
	return ids
}

// addBot puts a bot straight into the fake.
func (f *fakeBotAPI) addBot(username string, owner int) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nextID++
	f.bots[f.nextID] = &fakeBot{ID: f.nextID, Username: username, Name: username, Owner: owner}
	return f.nextID
}

func (f *fakeBotAPI) countRequests(prefix string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, r := range f.requests {
		if strings.HasPrefix(r, prefix) {
			n++
		}
	}
	return n
}

func botPlan(extra map[string]any) map[string]any {
	m := map[string]any{"username": "bot-hermes", "name": "Hermes", "disabled": false}
	for k, v := range extra {
		m[k] = v
	}
	return m
}

func TestBotUserLifecycle(t *testing.T) {
	f, c := newFakeBotAPI(t)
	h := newHarness(t, NewBotUserResource(), c)

	// Two bots first (one of them somebody else's), so that ours is on page 2.
	f.addBot("bot-a", fakeOwnerID)
	f.addBot("bot-b", fakeOtherID)
	state := h.mustCreate(h.object(botPlan(nil)))
	id := h.attr(state, "id").(int64)
	eq(t, "username", h.attr(state, "username"), "bot-hermes")
	eq(t, "name", h.attr(state, "name"), "Hermes")
	eq(t, "disabled", h.attr(state, "disabled"), false)
	eq(t, "owner_id", h.attr(state, "owner_id"), fakeOwnerID)
	// Only username and name are sent: the v2 API refuses other fields.
	eq(t, "create body", fmt.Sprint(f.lastCreateBody), "map[name:Hermes username:bot-hermes]")

	// Every v2 request carries the provider's own credential.
	for _, a := range f.auth {
		eq(t, "Authorization", a, "Bearer "+testJWT)
	}

	// A read finds it and changes nothing (a second plan shows no diff).
	if read := h.mustRead(state); !read.Equal(state) {
		t.Errorf("read changed the state:\n got  %v\n want %v", read, state)
	}

	// Update in place: new user name, name and status in one PUT, same id.
	plan := h.object(botPlan(map[string]any{"username": "bot-renamed", "name": "Renamed", "disabled": true, "id": id, "owner_id": fakeOwnerID}))
	next := h.mustUpdate(plan, state)
	eq(t, "id after update", h.attr(next, "id"), id)
	eq(t, "username after update", h.attr(next, "username"), "bot-renamed")
	eq(t, "disabled after update", h.attr(next, "disabled"), true)
	eq(t, "update body", fmt.Sprint(f.lastUpdateBody), "map[name:Renamed status:2 username:bot-renamed]")
	if b := f.bots[int(id)]; b.Username != "bot-renamed" || b.Name != "Renamed" || b.Status != 2 {
		t.Errorf("the bot on the server = %+v", b)
	}
	eq(t, "disabled after read", h.attr(h.mustRead(next), "disabled"), true)

	// Delete; a second delete is no error; a read then drops it.
	h.mustDelete(next)
	if _, ok := f.bots[int(id)]; ok {
		t.Error("the bot is still on the server")
	}
	h.mustDelete(next)
	if gone, errs := h.read(next); errs != "" || !gone.IsNull() {
		t.Errorf("read of a deleted bot = %v, %q; want the resource removed", gone, errs)
	}
}

// A bot cannot be created disabled: the provider creates it, then disables
// it. A name that is not configured is taken from the answer.
func TestBotUserCreateDisabledWithoutName(t *testing.T) {
	f, c := newFakeBotAPI(t)
	h := newHarness(t, NewBotUserResource(), c)
	state := h.mustCreate(h.object(map[string]any{"username": "bot-quiet", "disabled": true}))
	eq(t, "name from the server", h.attr(state, "name"), "bot-quiet")
	eq(t, "disabled", h.attr(state, "disabled"), true)
	eq(t, "status on the server", f.bots[int(h.attr(state, "id").(int64))].Status, 2)
	eq(t, "POST then PUT", fmt.Sprint(f.countRequests("POST /api/v2/user/bots"), f.countRequests("PUT /api/v2/user/bots/")), "1 1")
}

// Vikunja documents 403 for a bot you cannot read and nothing for one that does
// not exist: a bot that is not in the caller's own list counts as gone, a
// listed one is an error, whichever of 403 and 404 the read gave.
func TestBotUserReadSettlesGoneByTheList(t *testing.T) {
	for _, missingIs403 := range []bool{false, true} {
		f, c := newFakeBotAPI(t)
		f.missingIs403 = missingIs403
		h := newHarness(t, NewBotUserResource(), c)
		state := h.mustCreate(h.object(botPlan(nil)))
		id := int(h.attr(state, "id").(int64))

		delete(f.bots, id)
		if gone, errs := h.read(state); errs != "" || !gone.IsNull() {
			t.Errorf("missingIs403=%v: read of a vanished bot = %v, %q; want removed", missingIs403, gone, errs)
		}

		// A bot of someone else under that id: 403, not in our list: gone.
		f.bots[id] = &fakeBot{ID: id, Username: "bot-hermes", Owner: fakeOtherID}
		if gone, errs := h.read(state); errs != "" || !gone.IsNull() {
			t.Errorf("missingIs403=%v: read of a foreign bot = %v, %q; want removed", missingIs403, gone, errs)
		}
	}
}

// A 403 for a bot the caller still owns (it is in the caller's own list) is
// not "gone": the read answers from the list.
func TestBotUserReadFallsBackToTheList(t *testing.T) {
	f, c := newFakeBotAPI(t)
	h := newHarness(t, NewBotUserResource(), c)
	state := h.mustCreate(h.object(botPlan(nil)))
	f.forbidReads = true
	if read := h.mustRead(state); !read.Equal(state) {
		t.Errorf("read through the list changed the state:\n got  %v\n want %v", read, state)
	}
}

func TestBotUserListPagingWithoutTotalPages(t *testing.T) {
	f, c := newFakeBotAPI(t)
	f.noTotalPages = true
	h := newHarness(t, NewBotUserResource(), c)
	for i := 0; i < 5; i++ {
		f.addBot(fmt.Sprintf("bot-filler%d", i), fakeOwnerID)
	}
	state := h.mustCreate(h.object(botPlan(nil)))
	api, err := newV2API(c)
	if err != nil {
		t.Fatal(err)
	}
	b, err := api.findBot(context.Background(), h.attr(state, "id").(int64))
	if err != nil || b == nil || b.Username != "bot-hermes" {
		t.Errorf("findBot on page 3 without total_pages = %+v, %v", b, err)
	}
}

func TestBotUserImport(t *testing.T) {
	f, c := newFakeBotAPI(t)
	h := newHarness(t, NewBotUserResource(), c)
	id := f.addBot("bot-import", fakeOwnerID)
	st, errs := h.importState(strconv.Itoa(id))
	if errs != "" {
		t.Fatal(errs)
	}
	eq(t, "imported id", h.attr(st, "id"), id)
	// Read fills in the rest.
	read := h.mustRead(st)
	eq(t, "username after import", h.attr(read, "username"), "bot-import")
	eq(t, "owner after import", h.attr(read, "owner_id"), fakeOwnerID)

	for _, bad := range []string{"", "x", "0", "-3", "1/2"} {
		if _, errs := h.importState(bad); !strings.Contains(errs, "Invalid import id") {
			t.Errorf("import %q: %q", bad, errs)
		}
	}
}

// Plan time: a user name without the prefix is refused before anything is sent.
func TestBotUsernameMustStartWithBot(t *testing.T) {
	ctx := context.Background()
	_, c := newFakeBotAPI(t)
	h := newHarness(t, NewBotUserResource(), c)
	a := h.schema.Attributes["username"].(schema.StringAttribute)
	for in, valid := range map[string]bool{"bot-hermes": true, "bot-x": true, "bot-": false, "bot": false, "hermes": false, "Bot-hermes": false, " bot-x": false, "xbot-x": false, "": false} {
		var resp validator.StringResponse
		for _, v := range a.Validators {
			v.ValidateString(ctx, validator.StringRequest{ConfigValue: types.StringValue(in)}, &resp)
		}
		if resp.Diagnostics.HasError() == valid {
			t.Errorf("username %q: valid = %v, diagnostics %v", in, valid, resp.Diagnostics)
		}
	}
	var resp validator.StringResponse
	for _, v := range a.Validators {
		v.ValidateString(ctx, validator.StringRequest{ConfigValue: types.StringUnknown()}, &resp)
	}
	if resp.Diagnostics.HasError() {
		t.Errorf("an unknown username must pass: %v", resp.Diagnostics)
	}
	_, errs := h.create(h.object(botPlan(map[string]any{"username": "alice"})))
	if !strings.Contains(errs, "Creating bot user failed") || !strings.Contains(errs, "HTTP 422") {
		t.Errorf("the server's refusal is reported: %q", errs)
	}
}

// Everything a bot has is updated in place: no argument has a plan modifier
// that replaces the resource.
func TestBotUserHasNoReplacingArgument(t *testing.T) {
	_, c := newFakeBotAPI(t)
	h := newHarness(t, NewBotUserResource(), c)
	ctx := context.Background()
	for name, a := range h.schema.Attributes {
		var descriptions []string
		switch v := a.(type) {
		case schema.StringAttribute:
			for _, m := range v.PlanModifiers {
				descriptions = append(descriptions, m.Description(ctx))
			}
		case schema.Int64Attribute:
			for _, m := range v.PlanModifiers {
				descriptions = append(descriptions, m.Description(ctx))
			}
		case schema.BoolAttribute:
			for _, m := range v.PlanModifiers {
				descriptions = append(descriptions, m.Description(ctx))
			}
		default:
			t.Fatalf("%s: unexpected attribute type %T", name, a)
		}
		for _, d := range descriptions {
			if strings.Contains(d, "recreate") {
				t.Errorf("%s forces a replacement: %s", name, d)
			}
		}
	}
}

func TestBotUserErrorsLeakNothing(t *testing.T) {
	f, c := newFakeBotAPI(t)
	f.echoSecrets = true
	h := newHarness(t, NewBotUserResource(), c)
	_, errs := h.create(h.object(botPlan(nil)))
	if !strings.Contains(errs, "Creating bot user failed") || !strings.Contains(errs, "HTTP 422") {
		t.Fatalf("error = %q", errs)
	}
	for _, secret := range []string{echoedJWT, "eyJ", echoedAPIToken, "tk_"} {
		if strings.Contains(errs, secret) {
			t.Errorf("error contains %q: %s", secret, errs)
		}
	}
}

// With an API token as the provider's credential the bot routes answer 401:
// the error says what to use instead.
func TestBotUserWithAnAPITokenCredential(t *testing.T) {
	// The acceptance run sets the login variables; the provider refuses both.
	for _, name := range []string{envUsername, envPassword, envAPIToken} {
		t.Setenv(name, "")
	}
	_, srv := startFakeBotAPI(t)
	resp := configureWithToken(t, sp(srv.URL), nil, nil, sp("tk_"+strings.Repeat("0", 40)))
	if resp.Diagnostics.HasError() {
		t.Fatal(diagText(resp))
	}
	h := newHarness(t, NewBotUserResource(), resp.ResourceData.(*client.ClientWithResponses))
	_, errs := h.create(h.object(botPlan(nil)))
	for _, want := range []string{"Creating bot user failed", "HTTP 401", "logged-in user", "username and password"} {
		if !strings.Contains(errs, want) {
			t.Errorf("error %q does not contain %q", errs, want)
		}
	}
	if strings.Contains(errs, "tk_") {
		t.Errorf("error contains the token: %s", errs)
	}
}
