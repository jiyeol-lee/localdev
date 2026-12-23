package main

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

func TestDurableOperations(t *testing.T) {
	c := Config{data: t.TempDir(), idle: time.Hour, success: time.Minute, contended: time.Minute, abandon: time.Minute, claim: time.Minute,
		Repositories: map[string]Repository{"api": {}, "web": {}},
		Tools:        map[string]Tool{"check": {Action: "test", Command: "echo checked"}, "broken": {Action: "test", Command: "exit 2"}, "unit": {Command: "echo done"}}}
	e, err := openEngine(c)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { e.workers.Wait(); checkClose(t, e.db) }()
	ctx := context.Background()
	a, b, d := createWorkspace(t, e, "a"), createWorkspace(t, e, "b"), createWorkspace(t, e, "d")
	call := func(w Workspace, name string, args Args) progress {
		t.Helper()
		args.Workspace = w.ID
		v, err := e.call(ctx, Request{Name: name, Thread: w.Thread, Args: args})
		if err != nil {
			t.Fatal(name, err)
		}
		var p progress
		if b, ok := v.(json.RawMessage); ok {
			if err := json.Unmarshal(b, &p); err != nil {
				t.Fatal(err)
			}
		}
		return p
	}
	status := func(w Workspace, id string, want string) progress {
		t.Helper()
		p := call(w, "operation_status", Args{OperationID: id})
		if p.ID != id || p.Status != want {
			t.Fatalf("got %+v, want %s %s", p.Operation, id, want)
		}
		return p
	}
	claim := Args{Async: true, Services: []string{"api"}}
	call(a, "session_acquire", Args{Services: claim.Services})
	interrupted := call(b, "session_acquire", claim)
	if interrupted.Position != 1 || len(interrupted.BlockedBy) != 1 || interrupted.BlockedBy[0] != a.ID {
		t.Fatal(interrupted)
	}
	if _, err := e.call(ctx, Request{Name: "queue_cancel", Thread: a.Thread, Args: Args{OperationID: interrupted.ID}}); err == nil {
		t.Fatal("foreign cancellation accepted")
	}
	call(b, "unit", Args{})
	other := call(d, "session_acquire", Args{Async: true, Services: []string{"web"}})
	e.dispatch(ctx)
	status(d, other.ID, "ready")
	status(b, interrupted.ID, "queued")
	call(b, "queue_cancel", Args{OperationID: interrupted.ID})
	status(b, interrupted.ID, "cancelled")
	pending := call(b, "session_acquire", claim)
	reopen := func() {
		e.workers.Wait()
		checkClose(t, e.db)
		e, err = openEngine(c)
		if err != nil {
			t.Fatal(err)
		}
		e.reap()
		e.dispatch(ctx)
	}
	reopen()
	status(d, other.ID, "interrupted")
	status(b, pending.ID, "ready")
	call(b, "session_acquire", Args{Services: claim.Services})
	status(b, pending.ID, "succeeded")
	check := call(b, "check", Args{Async: true})
	e.dispatch(ctx)
	e.workers.Wait()
	if got := status(b, check.ID, "succeeded").Output; got != "checked" {
		t.Fatal(got)
	}
	broken := call(b, "broken", Args{Async: true})
	e.dispatch(ctx)
	e.workers.Wait()
	if status(b, broken.ID, "failed").Error == "" {
		t.Fatal("missing failure")
	}
	reopen()
	status(b, check.ID, "succeeded")
	status(b, broken.ID, "failed")
}

func TestReservationAndQueueExpiry(t *testing.T) {
	c := Config{data: t.TempDir(), idle: time.Hour, success: time.Hour, contended: time.Hour, claim: time.Millisecond, abandon: time.Millisecond, Repositories: map[string]Repository{"api": {}}}
	e, err := openEngine(c)
	if err != nil {
		t.Fatal(err)
	}
	defer checkClose(t, e.db)
	ctx := context.Background()
	for _, name := range []string{"abandoned", "unclaimed"} {
		w := createWorkspace(t, e, name)
		if name == "unclaimed" {
			e.c.abandon = time.Hour
		}
		raw, err := e.call(ctx, Request{Name: "session_acquire", Thread: w.Thread, Args: Args{Workspace: w.ID, Services: []string{"api"}, Async: true}})
		if err != nil {
			t.Fatal(err)
		}
		var o Operation
		if err = json.Unmarshal(raw.(json.RawMessage), &o); err != nil {
			t.Fatal(err)
		}
		if name == "unclaimed" {
			e.dispatch(ctx)
		}
		time.Sleep(5 * time.Millisecond)
		e.reap()
		e.dispatch(ctx)
		v, err := e.call(ctx, Request{Name: "operation_status", Thread: w.Thread, Args: Args{OperationID: o.ID}})
		if err != nil {
			t.Fatal(err)
		}
		if err = json.Unmarshal(v.(json.RawMessage), &o); err != nil || o.Status != "expired" {
			t.Fatal(err, o)
		}
		if len(e.state.Sessions)+len(e.state.Queue) != 0 {
			t.Fatal("expired resources retained")
		}
	}
}
