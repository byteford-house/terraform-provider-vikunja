package provider

import (
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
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
