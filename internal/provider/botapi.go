package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/byteford-house/terraform-provider-vikunja/internal/client"
)

// The bot users and the bot-owned API tokens use Vikunja's /api/v2 routes
// (/user/bots, /tokens). The generated client is built from the v1 Swagger
// document, which has neither /user/bots nor owner_id on the token list, and
// the v2 document is OpenAPI 3.1 (about 600 kB) that tools/convert-spec does
// not read. Seven small calls do not justify a second generated client and a
// second spec to keep in sync, so this file talks to them directly. It reuses
// the connection and the credential of the provider's own client: the same
// http.Client (write serialisation, retries) and the same request editors
// (the Authorization header).

const (
	apiPathV2 = "/api/v2"

	// botStatusActive and botStatusDisabled are the values of a bot's status
	// field: 0 active, 2 disabled.
	botStatusActive   = 0
	botStatusDisabled = 2

	botPrefix = "bot-"
)

// credentialHint is added to a 401 or 403 from a bot route. Bot users and
// their tokens are managed by a logged-in owner; see the README.
const credentialHint = "Vikunja only serves /user/bots and /tokens to a logged-in user (the provider's username and password), " +
	"not to an API token (api_token); the user must own the bot (see the README)"

// v2API sends requests to /api/v2 with the credential of the provider.
type v2API struct {
	base    string
	doer    client.HttpRequestDoer
	editors []client.RequestEditorFn
}

// newV2API derives the v2 client from the provider's generated client.
func newV2API(c *client.ClientWithResponses) (*v2API, error) {
	if c == nil {
		return nil, errors.New("the provider is not configured")
	}
	inner, ok := c.ClientInterface.(*client.Client)
	if !ok {
		return nil, errors.New("the provider's client is not the generated one")
	}
	base, ok := strings.CutSuffix(strings.TrimRight(inner.Server, "/"), apiPath)
	if !ok {
		return nil, fmt.Errorf("the API URL %q does not end in %s", inner.Server, apiPath)
	}
	return &v2API{base: base + apiPathV2, doer: inner.Client, editors: inner.RequestEditors}, nil
}

// do sends one request. in (when not nil) is the JSON body; a 2xx answer is
// decoded into out (when not nil). It returns the status and the raw body so
// that callers can treat 403 and 404 as they need. The error is never more
// than a scrubbed transport or decoding problem.
func (a *v2API) do(ctx context.Context, method, path string, query url.Values, in, out any) (int, []byte, error) {
	var body io.Reader
	if in != nil {
		raw, err := json.Marshal(in)
		if err != nil {
			return 0, nil, err
		}
		body = bytes.NewReader(raw)
	}
	target := a.base + path
	if len(query) > 0 {
		target += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, target, body)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Accept", "application/json")
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for _, edit := range a.editors {
		if err := edit(ctx, req); err != nil {
			return 0, nil, errors.New(scrub(err.Error()))
		}
	}
	resp, err := a.doer.Do(req)
	if err != nil {
		return 0, nil, errors.New(scrub(err.Error()))
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return resp.StatusCode, nil, errors.New(scrub(err.Error()))
	}
	if resp.StatusCode/100 == 2 && out != nil && len(raw) > 0 {
		if err := json.Unmarshal(raw, out); err != nil {
			return resp.StatusCode, raw, fmt.Errorf("unexpected answer from %s %s: %v", method, path, err)
		}
	}
	return resp.StatusCode, raw, nil
}

// v2Message returns what a v2 error body says: Vikunja's problem document has
// "detail" and "title"; "message" is the v1 spelling. Cut to a sane length;
// never the raw body.
func v2Message(body []byte) string {
	var m struct {
		Detail  string `json:"detail"`
		Title   string `json:"title"`
		Message string `json:"message"`
	}
	if json.Unmarshal(body, &m) != nil {
		return ""
	}
	msg := m.Detail
	if msg == "" {
		msg = m.Title
	}
	if msg == "" {
		msg = m.Message
	}
	if len(msg) > maxErrorLen {
		msg = msg[:maxErrorLen] + "..."
	}
	return msg
}

// v2Failure describes an unexpected answer of a v2 route for a diagnostic. A
// 401 or 403 gets the hint about the credential. Secrets are scrubbed.
func v2Failure(status int, body []byte, secrets ...string) string {
	msg := fmt.Sprintf("HTTP %d", status)
	if m := v2Message(body); m != "" {
		msg += ": " + m
	}
	if status == http.StatusUnauthorized || status == http.StatusForbidden {
		msg += ". " + credentialHint
	}
	return scrub(msg, secrets...)
}

// botUser is a bot user as /user/bots sends and receives it. Only the fields
// the provider uses; the rest of the answer is ignored.
type botUser struct {
	ID         int64  `json:"id"`
	Username   string `json:"username"`
	Name       string `json:"name"`
	Status     int64  `json:"status"`
	BotOwnerID int64  `json:"bot_owner_id"`
}

// botCreateBody is what POST /user/bots needs. The v2 API refuses fields it
// does not know, so the read-only ones are never sent.
type botCreateBody struct {
	Username string `json:"username"`
	Name     string `json:"name,omitempty"`
}

// botUpdateBody is what PUT /user/bots/{bot} replaces; status is required.
type botUpdateBody struct {
	Username string `json:"username"`
	Name     string `json:"name"`
	Status   int64  `json:"status"`
}

// page is the envelope of a v2 list.
type page[T any] struct {
	Items      []T `json:"items"`
	TotalPages int `json:"total_pages"`
}

// listV2 walks the pages of a v2 list and calls match for each item until it
// returns true. The end is total_pages, or an empty page when the server does
// not send it, so a missing total_pages costs a request and never a wrong
// "not found" (a server may cap per_page below what was asked for).
func listV2[T any](ctx context.Context, a *v2API, path string, extra url.Values, match func(T) bool) (found bool, status int, body []byte, err error) {
	for pageNo := 1; pageNo <= maxPages; pageNo++ {
		q := url.Values{}
		for k, v := range extra {
			q[k] = v
		}
		q.Set("page", strconv.Itoa(pageNo))
		q.Set("per_page", strconv.Itoa(listPageSize))
		var p page[T]
		status, body, err = a.do(ctx, http.MethodGet, path, q, nil, &p)
		if err != nil || status != http.StatusOK {
			return false, status, body, err
		}
		for _, item := range p.Items {
			if match(item) {
				return true, status, body, nil
			}
		}
		if len(p.Items) == 0 || (p.TotalPages > 0 && pageNo >= p.TotalPages) {
			return false, status, body, nil
		}
	}
	return false, http.StatusOK, nil, nil
}

// findBot looks a bot up in GET /user/bots, which lists only the bots the
// caller owns. It returns (nil, nil) when no page lists it.
func (a *v2API) findBot(ctx context.Context, id int64) (*botUser, error) {
	var hit botUser
	found, status, body, err := listV2(ctx, a, "/user/bots", nil, func(b botUser) bool {
		if b.ID == id {
			hit = b
			return true
		}
		return false
	})
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("listing bots: %s", v2Failure(status, body))
	}
	if !found {
		return nil, nil
	}
	return &hit, nil
}

// getBot reads one bot. It returns (nil, nil) when the bot is gone, that is
// when the read answers 404 or 403 (Vikunja refuses a bot you do not own, and
// the answer for an id that does not exist is not documented) and the list of
// the caller's own bots does not have it either.
func (a *v2API) getBot(ctx context.Context, id int64) (*botUser, error) {
	var b botUser
	status, body, err := a.do(ctx, http.MethodGet, "/user/bots/"+strconv.FormatInt(id, 10), nil, nil, &b)
	if err != nil {
		return nil, err
	}
	switch status {
	case http.StatusOK:
		return &b, nil
	case http.StatusNotFound, http.StatusForbidden:
		listed, lerr := a.findBot(ctx, id)
		if lerr != nil {
			return nil, fmt.Errorf("%s; and looking for the bot in the list failed: %v", v2Failure(status, body), lerr)
		}
		return listed, nil
	}
	return nil, errors.New(v2Failure(status, body))
}

func (a *v2API) createBot(ctx context.Context, username, name string) (*botUser, error) {
	var b botUser
	status, body, err := a.do(ctx, http.MethodPost, "/user/bots", nil, botCreateBody{Username: username, Name: name}, &b)
	if err != nil {
		return nil, err
	}
	if status != http.StatusCreated && status != http.StatusOK || b.ID == 0 {
		return nil, errors.New(v2Failure(status, body))
	}
	return &b, nil
}

func (a *v2API) updateBot(ctx context.Context, id int64, in botUpdateBody) (*botUser, error) {
	var b botUser
	status, body, err := a.do(ctx, http.MethodPut, "/user/bots/"+strconv.FormatInt(id, 10), nil, in, &b)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK || b.ID == 0 {
		return nil, errors.New(v2Failure(status, body))
	}
	return &b, nil
}

// deleteBot deletes a bot and everything that belongs to it. A bot that is
// already gone is what delete wants.
func (a *v2API) deleteBot(ctx context.Context, id int64) error {
	status, body, err := a.do(ctx, http.MethodDelete, "/user/bots/"+strconv.FormatInt(id, 10), nil, nil, nil)
	if err != nil {
		return err
	}
	switch status {
	case http.StatusNoContent, http.StatusOK, http.StatusNotFound:
		return nil
	case http.StatusForbidden:
		if listed, lerr := a.findBot(ctx, id); lerr == nil && listed == nil {
			return nil
		}
	}
	return errors.New(v2Failure(status, body))
}

// botToken is an API token of a bot as /tokens sends it.
type botToken struct {
	ID    int64  `json:"id"`
	Token string `json:"token"`
}

// botTokenBody is what POST /tokens needs for a bot.
type botTokenBody struct {
	Title       string              `json:"title"`
	ExpiresAt   string              `json:"expires_at"`
	OwnerID     int64               `json:"owner_id"`
	Permissions map[string][]string `json:"permissions"`
}

func (a *v2API) createBotToken(ctx context.Context, in botTokenBody) (*botToken, error) {
	var t botToken
	status, body, err := a.do(ctx, http.MethodPost, "/tokens", nil, in, &t)
	if err != nil {
		return nil, err
	}
	if status != http.StatusCreated && status != http.StatusOK || t.ID == 0 || t.Token == "" {
		return nil, errors.New(v2Failure(status, body, t.Token))
	}
	return &t, nil
}

// botTokenExists reports whether GET /tokens?owner_id=<bot> lists the token.
// When Vikunja refuses the list (403) or has no such bot (404), the bot may be
// gone, and its tokens went with it: that is settled by the list of the
// caller's own bots, so a wrong credential is an error and not "gone".
func (a *v2API) botTokenExists(ctx context.Context, botID, tokenID int64) (bool, error) {
	found, status, body, err := listV2(ctx, a, "/tokens", url.Values{"owner_id": {strconv.FormatInt(botID, 10)}}, func(t botToken) bool { return t.ID == tokenID })
	if err != nil {
		return false, err
	}
	switch status {
	case http.StatusOK:
		return found, nil
	case http.StatusNotFound, http.StatusForbidden:
		listed, lerr := a.findBot(ctx, botID)
		if lerr != nil {
			return false, fmt.Errorf("%s; and looking for the bot in the list failed: %v", v2Failure(status, body), lerr)
		}
		if listed == nil {
			return false, nil
		}
	}
	return false, fmt.Errorf("listing the tokens of bot %d: %s", botID, v2Failure(status, body))
}

// deleteBotToken deletes a token of a bot. A token that is already gone, or
// whose bot is gone, is what delete wants.
func (a *v2API) deleteBotToken(ctx context.Context, botID, tokenID int64) error {
	status, body, err := a.do(ctx, http.MethodDelete, "/tokens/"+strconv.FormatInt(tokenID, 10), nil, nil, nil)
	if err != nil {
		return err
	}
	switch status {
	case http.StatusNoContent, http.StatusOK, http.StatusNotFound:
		return nil
	case http.StatusForbidden:
		if listed, lerr := a.findBot(ctx, botID); lerr == nil && listed == nil {
			return nil
		}
	}
	return errors.New(v2Failure(status, body))
}
