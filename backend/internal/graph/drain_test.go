package graph

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"ikhnos/internal/store"
)

// fakeNeo4j answers the HTTP transaction endpoint as a Neo4j that accepts every statement and returns no rows, and keeps what it
// was sent. It stands in for the database where what is under test is what the server sends and when, not what Neo4j does
// with it (that is graph_test.go's, against a real Neo4j).
type fakeNeo4j struct {
	mu    sync.Mutex
	stmts []wireStmt
}

func (f *fakeNeo4j) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var req wireReq
	b, _ := io.ReadAll(r.Body)
	if err := json.Unmarshal(b, &req); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	f.mu.Lock()
	f.stmts = append(f.stmts, req.Statements...)
	f.mu.Unlock()
	results := make([]map[string]any, len(req.Statements))
	for i := range results {
		results[i] = map[string]any{"columns": []string{}, "data": []any{}}
	}
	json.NewEncoder(w).Encode(map[string]any{"results": results, "errors": []any{}})
}

// moves is how many statements created or merged events.
func (f *fakeNeo4j) moves() []wireStmt {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []wireStmt
	for _, s := range f.stmts {
		if strings.Contains(s.Statement, ":Event") {
			out = append(out, s)
		}
	}
	return out
}

// failDeleteEvents is a buffer whose removal of moved events fails.
type failDeleteEvents struct {
	store.Store
	deletes atomic.Int32
}

func (f *failDeleteEvents) DeleteEvents(context.Context, string, []int64) error {
	f.deletes.Add(1)
	return errors.New("database is locked")
}

func drainRig(t *testing.T) (*fakeNeo4j, *store.SQLite, *DB) {
	t.Helper()
	neo := &fakeNeo4j{}
	srv := httptest.NewServer(neo)
	t.Cleanup(srv.Close)
	c, err := NewClient(Config{URL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.OpenSQLite(filepath.Join(t.TempDir(), "s.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return neo, st, NewDB(c)
}

// Events moved into the graph whose removal from the buffer then fails are not moved again and again in the same drain: the
// drain stops, and the events stay buffered for the next one (which merges them, see the next test).
func TestADrainWhoseBufferRemovalFailsStopsInsteadOfMovingTheEventsAgain(t *testing.T) {
	neo, st, db := drainRig(t)
	ctx := context.Background()
	if err := st.AddEvents(ctx, "o", []store.Event{{At: time.Now(), Kind: "service-scaled", TargetKind: "service", TargetID: "s-1"}}); err != nil {
		t.Fatal(err)
	}
	inner := &failDeleteEvents{Store: st}
	s := Wrap(inner, db, slog.New(slog.NewTextHandler(io.Discard, nil)))
	s.drainEvents(ctx, "o")
	if n := len(neo.moves()); n != 1 {
		t.Fatalf("the events were sent to the graph %d times in one drain, want once", n)
	}
	if inner.deletes.Load() != 1 {
		t.Fatalf("%d removals tried", inner.deletes.Load())
	}
	if left, _ := st.ListEvents(ctx, "o", store.EventQuery{}); len(left) != 1 {
		t.Fatalf("%d events left in the buffer, want the 1 that could not be removed", len(left))
	}
}

// A move of buffered events can be repeated without a second copy: it merges each event on its buffer id (and time) rather than
// creating it, and carries the buffer's ids to merge on.
func TestBufferedEventsAreMergedOnTheirBufferID(t *testing.T) {
	neo, st, db := drainRig(t)
	ctx := context.Background()
	at := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	if err := st.AddEvents(ctx, "o", []store.Event{
		{At: at, Kind: "service-scaled", TargetKind: "service", TargetID: "s-1"},
		{At: at.Add(time.Second), Kind: "service-scaled", TargetKind: "service", TargetID: "s-2"},
	}); err != nil {
		t.Fatal(err)
	}
	buffered, _ := st.ListEvents(ctx, "o", store.EventQuery{})
	Wrap(st, db, nil).drainEvents(ctx, "o")
	moves := neo.moves()
	if len(moves) != 1 || !strings.Contains(moves[0].Statement, "MERGE (e:Event {org:$org, bufferId: row.bid") || strings.Contains(moves[0].Statement, "CREATE (e:Event") {
		t.Fatalf("the move does not merge on the buffer id:\n%v", moves)
	}
	rows, _ := moves[0].Parameters["rows"].([]any)
	got := map[int64]bool{}
	for _, r := range rows {
		bid, _ := r.(map[string]any)["bid"].(float64)
		got[int64(bid)] = true
	}
	for _, e := range buffered {
		if e.ID == 0 || !got[e.ID] {
			t.Fatalf("buffer id %d is not among the merged rows %v", e.ID, rows)
		}
	}
	if left, _ := st.ListEvents(ctx, "o", store.EventQuery{}); len(left) != 0 {
		t.Fatalf("%d events left in the buffer after a move that worked", len(left))
	}
}
