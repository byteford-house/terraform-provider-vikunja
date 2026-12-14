package provider

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/byteford-house/terraform-provider-vikunja/internal/client"
)

// Vikunja on SQLite answers 500 "database is locked" to concurrent writes
// (seen when Terraform destroyed two projects in parallel), so the API client
// must send one write at a time.
func TestAPIClientSerializesWrites(t *testing.T) {
	var inFlight, maxInFlight atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := inFlight.Add(1)
		for {
			m := maxInFlight.Load()
			if n <= m || maxInFlight.CompareAndSwap(m, n) {
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
		inFlight.Add(-1)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	c, err := newAPIClient(srv.Client(), srv.URL, "token")
	if err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	for i := 1; i <= 8; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			if _, err := c.DeleteProjectWithResponse(t.Context(), id); err != nil {
				t.Error(err)
			}
		}(i)
	}
	wg.Wait()

	if got := maxInFlight.Load(); got != 1 {
		t.Fatalf("up to %d writes were in flight at once, want 1", got)
	}
}

// Reads stay concurrent; only writes are serialized.
func TestAPIClientDoesNotSerializeReads(t *testing.T) {
	var inFlight atomic.Int32
	bothIn := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if inFlight.Add(1) == 2 {
			close(bothIn)
		}
		select {
		case <-bothIn:
		case <-time.After(2 * time.Second):
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	c, err := newAPIClient(srv.Client(), srv.URL, "token")
	if err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	for i := 1; i <= 2; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			_, _ = c.GetProjectWithResponse(t.Context(), id)
		}(i)
	}
	wg.Wait()

	select {
	case <-bothIn:
	default:
		t.Fatal("two reads were never in flight together")
	}
}

// The server answers a write with a bare 500 while one of its own background
// listeners (notifications, audit rows) is committing: the request's
// transaction is rolled back at once and nothing was applied. serialWrites
// cannot see those writes, so the client has to repeat the request.
func TestAPIClientRetriesFailedWrites(t *testing.T) {
	var calls atomic.Int32
	var mu sync.Mutex
	var bodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies = append(bodies, string(b))
		mu.Unlock()
		if calls.Add(1) <= 2 {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"message":"Internal Server Error"}`))
			return
		}
		w.WriteHeader(http.StatusCreated)
	}))
	defer srv.Close()

	c, err := newAPIClient(srv.Client(), srv.URL, "token")
	if err != nil {
		t.Fatal(err)
	}
	username := "alice"
	resp, err := c.AddTeamMemberWithResponse(t.Context(), 1, client.ModelsTeamMember{Username: &username})
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode() != http.StatusCreated {
		t.Fatalf("status = %d, want 201 after the retries", resp.StatusCode())
	}
	if got := calls.Load(); got != 3 {
		t.Fatalf("server saw %d requests, want 3", got)
	}
	for i, b := range bodies {
		if !strings.Contains(b, `"alice"`) {
			t.Errorf("attempt %d sent body %q, want the original JSON body", i+1, b)
		}
	}
}

// A 500 that does not go away is reported as it is, after a bounded number
// of attempts.
func TestAPIClientGivesUpOnPersistentServerError(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	c, err := newAPIClient(srv.Client(), srv.URL, "token")
	if err != nil {
		t.Fatal(err)
	}
	resp, err := c.DeleteProjectWithResponse(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode() != http.StatusInternalServerError {
		t.Fatalf("status = %d, want the server's 500", resp.StatusCode())
	}
	if got := calls.Load(); got != lockedRetryAttempts {
		t.Fatalf("server saw %d requests, want %d", got, lockedRetryAttempts)
	}
}

// Only writes that failed with a 500 are repeated: a read has no lock to
// wait for, and a 4xx is the server's answer.
func TestAPIClientDoesNotRetryReadsOrClientErrors(t *testing.T) {
	var calls atomic.Int32
	status := http.StatusInternalServerError
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(status)
	}))
	defer srv.Close()

	c, err := newAPIClient(srv.Client(), srv.URL, "token")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.GetProjectWithResponse(t.Context(), 1); err != nil {
		t.Fatal(err)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("a failed GET was sent %d times, want 1", got)
	}

	calls.Store(0)
	status = http.StatusForbidden
	if _, err := c.DeleteProjectWithResponse(t.Context(), 1); err != nil {
		t.Fatal(err)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("a 403 was sent %d times, want 1", got)
	}
}

// A retry happens while the write lock is still held, so a second write
// cannot slip in between and the server still sees one write at a time.
func TestAPIClientRetriesStaySerialized(t *testing.T) {
	var inFlight, maxInFlight, failed atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := inFlight.Add(1)
		defer inFlight.Add(-1)
		for {
			m := maxInFlight.Load()
			if n <= m || maxInFlight.CompareAndSwap(m, n) {
				break
			}
		}
		time.Sleep(5 * time.Millisecond)
		if failed.CompareAndSwap(0, 1) {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	c, err := newAPIClient(srv.Client(), srv.URL, "token")
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := 1; i <= 4; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			resp, err := c.DeleteProjectWithResponse(t.Context(), id)
			if err != nil {
				t.Error(err)
			} else if resp.StatusCode() != http.StatusOK {
				t.Errorf("delete %d: status %d, want 200", id, resp.StatusCode())
			}
		}(i)
	}
	wg.Wait()
	if got := maxInFlight.Load(); got != 1 {
		t.Fatalf("up to %d writes were in flight at once, want 1", got)
	}
}

// The context ends the wait between attempts.
func TestAPIClientRetryStopsWhenContextEnds(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	c, err := newAPIClient(srv.Client(), srv.URL, "token")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, err := c.DeleteProjectWithResponse(ctx, 1); err == nil {
		t.Fatal("want an error once the context ended")
	}
	if d := time.Since(start); d > time.Second {
		t.Fatalf("took %v to notice the cancelled context", d)
	}
}

// POST /login writes too (it can meet the same server-side lock), and the
// acceptance test checks log in after every apply.
func TestLoginRetriesAFailedAttempt(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"token":"` + testJWT + `"}`))
	}))
	defer srv.Close()

	base, err := apiURL(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	token, err := login(t.Context(), srv.Client(), base, "admin", testPassword)
	if err != nil {
		t.Fatal(err)
	}
	if token != testJWT {
		t.Fatalf("token = %q, want the one from the second answer", token)
	}
}
