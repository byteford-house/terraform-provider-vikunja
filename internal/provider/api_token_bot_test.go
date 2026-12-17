package provider

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/byteford-house/terraform-provider-vikunja/internal/client"
)

// The bot mode of vikunja_api_token: a token for a bot that the provider's
// user owns, made with the provider's own credential and owner_id.

func botTokenPlan(botID int, extra map[string]any) map[string]any {
	m := map[string]any{
		"bot_id": botID, "title": "hermes", "expires_at": "2030-01-02T03:04:05Z",
		"permissions": map[string][]string{"projects": {"read_all"}, "tasks": {"read_all", "update"}},
	}
	for k, v := range extra {
		m[k] = v
	}
	return m
}

func TestAPITokenForBotLifecycle(t *testing.T) {
	f, c := newFakeBotAPI(t)
	h := newHarness(t, NewAPITokenResource(), c)
	bot := f.addBot("bot-hermes", fakeOwnerID)

	// Three tokens, so that the third is on page 2 of the bot's list.
	h.mustCreate(h.object(botTokenPlan(bot, map[string]any{"title": "one"})))
	h.mustCreate(h.object(botTokenPlan(bot, map[string]any{"title": "two"})))
	state := h.mustCreate(h.object(botTokenPlan(bot, map[string]any{"expires_at": "2031-05-06T07:08:09Z"})))
	id := h.attr(state, "id").(int64)
	eq(t, "token", h.attr(state, "token"), fmt.Sprintf("tk_%040x", id))
	eq(t, "bot_id", h.attr(state, "bot_id"), bot)
	eq(t, "username", h.attr(state, "username"), nil)
	eq(t, "password", h.attr(state, "password"), nil)

	// The API got what was configured, with the bot as owner_id.
	sent := f.lastTokenBody
	eq(t, "owner_id sent", sent["owner_id"], float64(bot))
	eq(t, "title sent", sent["title"], "hermes")
	eq(t, "expires_at sent", sent["expires_at"], "2031-05-06T07:08:09Z")
	perms := sent["permissions"].(map[string]any)
	got := []string{}
	for _, p := range perms["tasks"].([]any) {
		got = append(got, fmt.Sprint(p))
	}
	sort.Strings(got)
	eq(t, "tasks permissions sent", got, []string{"read_all", "update"})

	// The token is the bot's, not the owner's.
	own := 0
	for _, tk := range f.tokens {
		if tk.Owner == fakeOwnerID {
			own++
		}
	}
	if own != 0 || len(f.tokens) != 3 {
		t.Errorf("tokens: owner %d, all %d; want 0 and 3 (all the bot's)", own, len(f.tokens))
	}

	// No login as the bot (or as anybody else): the one login is the
	// provider's own, and every v2 request uses its JWT.
	eq(t, "logins", f.logs, 1)
	for _, a := range f.auth {
		eq(t, "Authorization", a, "Bearer "+testJWT)
	}

	// A read finds the token on page 2 and changes nothing.
	if read := h.mustRead(state); !read.Equal(state) {
		t.Errorf("read changed the state:\n got  %v\n want %v", read, state)
	}

	// Delete removes that token only; a second delete is no error; a read
	// then drops it.
	h.mustDelete(state)
	if _, ok := f.tokens[int(id)]; ok || len(f.tokens) != 2 {
		t.Errorf("tokens after delete: %v", f.tokens)
	}
	h.mustDelete(state)
	if gone, errs := h.read(state); errs != "" || !gone.IsNull() {
		t.Errorf("read of a deleted token = %v, %q; want the resource removed", gone, errs)
	}
	if _, errs := h.update(state, state); !strings.Contains(errs, "cannot be updated") {
		t.Errorf("update must refuse, got %q", errs)
	}
}

// A bot of somebody else, or one that does not exist, gets no token.
func TestAPITokenForBotNotOwned(t *testing.T) {
	f, c := newFakeBotAPI(t)
	h := newHarness(t, NewAPITokenResource(), c)
	foreign := f.addBot("bot-foreign", fakeOtherID)
	for _, id := range []int{foreign, 999} {
		_, errs := h.create(h.object(botTokenPlan(id, nil)))
		if !strings.Contains(errs, "Creating API token failed") || !strings.Contains(errs, "HTTP 403") {
			t.Errorf("bot %d: error = %q", id, errs)
		}
	}
	if len(f.tokens) != 0 {
		t.Errorf("tokens were made: %v", f.tokens)
	}
}

// Deleting the bot deletes its tokens: a token whose bot is gone is gone, in
// read and in delete (Terraform may delete the bot first when it is removed
// from the configuration together with the token).
func TestAPITokenForBotThatIsGone(t *testing.T) {
	f, c := newFakeBotAPI(t)
	h := newHarness(t, NewAPITokenResource(), c)
	bot := f.addBot("bot-hermes", fakeOwnerID)
	state := h.mustCreate(h.object(botTokenPlan(bot, nil)))

	f.mu.Lock()
	delete(f.bots, bot)
	delete(f.tokens, int(h.attr(state, "id").(int64)))
	f.mu.Unlock()

	if gone, errs := h.read(state); errs != "" || !gone.IsNull() {
		t.Errorf("read = %v, %q; want the resource removed", gone, errs)
	}
	h.mustDelete(state)
}

// A bot that is no longer the caller's (403 on its token list, and not in the
// caller's own bots) takes its token with it.
func TestAPITokenForBotThatLeftTheCaller(t *testing.T) {
	f, c := newFakeBotAPI(t)
	h := newHarness(t, NewAPITokenResource(), c)
	bot := f.addBot("bot-hermes", fakeOwnerID)
	state := h.mustCreate(h.object(botTokenPlan(bot, nil)))
	f.bots[bot].Owner = fakeOtherID // the caller no longer owns it: 403, and not in the caller's list
	if gone, errs := h.read(state); errs != "" || !gone.IsNull() {
		t.Errorf("a bot that left the caller counts as gone: %v, %q", gone, errs)
	}
}

// A refused token list for a bot the caller still owns is an error: a read
// must not drop the token from the state because the credential is wrong.
func TestAPITokenForBotReadRefusedIsAnError(t *testing.T) {
	f, c := newFakeBotAPI(t)
	h := newHarness(t, NewAPITokenResource(), c)
	bot := f.addBot("bot-hermes", fakeOwnerID)
	state := h.mustCreate(h.object(botTokenPlan(bot, nil)))
	f.forbidTokenList = true
	got, errs := h.read(state)
	if !strings.Contains(errs, "Reading API token failed") || !strings.Contains(errs, "HTTP 403") {
		t.Errorf("read error = %q", errs)
	}
	if !got.Equal(state) {
		t.Errorf("a refused read changed the state: %v", got)
	}
}

// With an API token as the provider's credential the routes answer 401; the
// error says what to use instead, and no token value is in it.
func TestAPITokenForBotWithAnAPITokenCredential(t *testing.T) {
	// The acceptance run sets the login variables; the provider refuses both.
	for _, name := range []string{envUsername, envPassword, envAPIToken} {
		t.Setenv(name, "")
	}
	_, srv := startFakeBotAPI(t)
	token := "tk_" + strings.Repeat("0", 40)
	resp := configureWithToken(t, sp(srv.URL), nil, nil, sp(token))
	if resp.Diagnostics.HasError() {
		t.Fatal(diagText(resp))
	}
	h := newHarness(t, NewAPITokenResource(), resp.ResourceData.(*client.ClientWithResponses))
	state := h.object(botTokenPlan(5, map[string]any{"id": 9, "token": "tk_" + strings.Repeat("1", 40)}))
	_, createErrs := h.create(h.object(botTokenPlan(5, nil)))
	_, readErrs := h.read(state)
	deleteErrs := h.delete(state)
	for what, errs := range map[string]string{"create": createErrs, "read": readErrs, "delete": deleteErrs} {
		for _, want := range []string{"API token failed", "HTTP 401", "logged-in user"} {
			if !strings.Contains(errs, want) {
				t.Errorf("%s error %q does not contain %q", what, errs, want)
			}
		}
		if strings.Contains(errs, "tk_") {
			t.Errorf("%s error contains a token: %s", what, errs)
		}
	}
}

// Exactly one of the two modes: bot_id, or username together with password.
func TestAPITokenConfigNeedsExactlyOneMode(t *testing.T) {
	ctx := context.Background()
	_, c := newFakeBotAPI(t)
	h := newHarness(t, NewAPITokenResource(), c)
	base := map[string]any{"title": "t", "expires_at": "2030-01-02T03:04:05Z", "permissions": map[string][]string{"projects": {"read_all"}}}
	with := func(extra map[string]any) map[string]any {
		m := map[string]any{}
		for k, v := range base {
			m[k] = v
		}
		for k, v := range extra {
			m[k] = v
		}
		return m
	}
	for name, tc := range map[string]struct {
		attrs   map[string]any
		wantErr string // "" means valid
	}{
		"bot only":               {with(map[string]any{"bot_id": 5}), ""},
		"login only":             {with(map[string]any{"username": "u", "password": "p"}), ""},
		"both":                   {with(map[string]any{"bot_id": 5, "username": "u", "password": "p"}), "Conflicting token modes"},
		"bot and username":       {with(map[string]any{"bot_id": 5, "username": "u"}), "Conflicting token modes"},
		"bot and password":       {with(map[string]any{"bot_id": 5, "password": "p"}), "Conflicting token modes"},
		"neither":                {with(nil), "Missing token mode"},
		"username only":          {with(map[string]any{"username": "u"}), "Missing password"},
		"password only":          {with(map[string]any{"password": "p"}), "Missing username"},
		"unknown bot_id":         {with(map[string]any{"bot_id": tftypes.UnknownValue}), ""},
		"unknown username":       {with(map[string]any{"username": tftypes.UnknownValue, "password": "p"}), ""},
		"unknown, plus username": {with(map[string]any{"bot_id": tftypes.UnknownValue, "username": "u"}), "Conflicting token modes"},
		"empty strings are set":  {with(map[string]any{"username": "", "password": ""}), ""},
		"bot and empty username": {with(map[string]any{"bot_id": 5, "username": ""}), "Conflicting token modes"},
	} {
		attrs := tc.attrs
		cfg := tfsdk.Config{Schema: h.schema, Raw: h.object(attrs)}
		var resp resource.ValidateConfigResponse
		h.r.(resource.ResourceWithValidateConfig).ValidateConfig(ctx, resource.ValidateConfigRequest{Config: cfg}, &resp)
		errs := diagString(resp.Diagnostics.Errors())
		switch {
		case tc.wantErr == "" && errs != "":
			t.Errorf("%s: unexpected error %q", name, errs)
		case tc.wantErr != "" && !strings.Contains(errs, tc.wantErr):
			t.Errorf("%s: error %q does not contain %q", name, errs, tc.wantErr)
		}
	}
}

// bot_id must be a positive id and replaces the token when it changes; the
// arguments of both modes are optional on their own (ValidateConfig requires
// the mode), while expires_at, permissions and title stay required.
func TestAPITokenBotModeSchema(t *testing.T) {
	ctx := context.Background()
	_, c := newFakeBotAPI(t)
	h := newHarness(t, NewAPITokenResource(), c)
	for _, name := range []string{"expires_at", "permissions", "title"} {
		if !h.schema.Attributes[name].IsRequired() {
			t.Errorf("%s must stay required", name)
		}
	}
	if !h.schema.Attributes["token"].IsSensitive() || !h.schema.Attributes["token"].IsComputed() {
		t.Error("token must be sensitive and computed")
	}
	for _, name := range []string{"username", "password", "bot_id"} {
		if !h.schema.Attributes[name].IsOptional() {
			t.Errorf("%s must be optional", name)
		}
	}
	bot := h.schema.Attributes["bot_id"].(schema.Int64Attribute)
	for in, valid := range map[int64]bool{1: true, 42: true, 0: false, -1: false} {
		var resp validator.Int64Response
		for _, v := range bot.Validators {
			v.ValidateInt64(ctx, validator.Int64Request{ConfigValue: types.Int64Value(in)}, &resp)
		}
		if resp.Diagnostics.HasError() == valid {
			t.Errorf("bot_id %d: valid = %v, diagnostics %v", in, valid, resp.Diagnostics)
		}
	}
	replaces := false
	for _, m := range bot.PlanModifiers {
		replaces = replaces || strings.Contains(m.Description(ctx), "recreate")
	}
	if !replaces {
		t.Error("changing bot_id must replace the token")
	}
}
