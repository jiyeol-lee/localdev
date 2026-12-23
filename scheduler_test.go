package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func createWorkspace(t *testing.T, e *Engine, thread string) Workspace {
	t.Helper()
	w, err := e.create(thread)
	if err != nil {
		t.Fatal(err)
	}
	return w
}

func TestRetryAndHandoff(t *testing.T) {
	t.Setenv("DOCKER_HOST", "unix://"+filepath.Join(t.TempDir(), "absent.sock"))
	c := Config{data: t.TempDir(), failure: time.Second, success: time.Millisecond, idle: time.Hour, contended: 200 * time.Millisecond,
		Tools: map[string]Tool{"fail": {Exclusive: true, Command: "exit 1"}, "pass": {Exclusive: true, Command: "echo ok"}}}
	e, err := openEngine(c)
	if err != nil {
		t.Fatal(err)
	}
	defer checkClose(t, e.db)
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	call := func(name string, w Workspace) (any, error) {
		return e.call(ctx, Request{Name: name, Thread: w.Thread, Args: Args{Workspace: w.ID}})
	}
	a := createWorkspace(t, e, "feature")
	b := createWorkspace(t, e, "fix")
	if _, err = call("fail", a); err == nil {
		t.Fatal("expected failing test")
	}
	lease := e.state.Sessions[a.ID].Lease
	done := make(chan error, 1)
	go func() { _, err := call("pass", b); done <- err }()
	for {
		v, err := call("workspace_status", a)
		if err != nil {
			t.Fatal(err)
		}
		var s State
		if err := json.Unmarshal(v.(json.RawMessage), &s); err != nil {
			t.Fatal(err)
		}
		if len(s.Queue) == 1 {
			if s.Queue[0].Workspace != b.ID || s.Sessions[a.ID] == nil {
				t.Fatal(s)
			}
			break
		}
		if ctx.Err() != nil {
			t.Fatal("B never queued")
		}
		time.Sleep(time.Millisecond)
	}
	if _, err = call("pass", a); err != nil {
		t.Fatal(err)
	}
	if err = <-done; err != nil {
		t.Fatal(err)
	}
	if e.state.Sessions[b.ID] == nil {
		t.Fatal("handoff failed")
	}
	if _, err = e.call(ctx, Request{Name: "session_release", Thread: a.Thread, Args: Args{Workspace: a.ID}, Lease: lease}); err == nil {
		t.Fatal("late release accepted")
	}
}
func TestRestore(t *testing.T) {
	c := Config{data: t.TempDir()}
	e, err := openEngine(c)
	if err != nil {
		t.Fatal(err)
	}
	w := createWorkspace(t, e, "cli/123")
	checkClose(t, e.db)
	next, err := openEngine(c)
	if err != nil {
		t.Fatal(err)
	}
	defer checkClose(t, next.db)
	again := createWorkspace(t, next, "cli/123")
	if again.ID != w.ID || filepath.Base(again.Path) != w.ID {
		t.Fatal(again)
	}
}

func TestBoundClientCannotReleaseOtherWorkspace(t *testing.T) {
	c := Config{data: t.TempDir(), idle: time.Hour, Repositories: map[string]Repository{"web": {}}}
	e, err := openEngine(c)
	if err != nil {
		t.Fatal(err)
	}
	defer checkClose(t, e.db)
	ctx := context.Background()
	w := createWorkspace(t, e, "Alice")
	if _, err := e.call(ctx, Request{Name: "session_acquire", Thread: w.Thread, Args: Args{Workspace: w.ID, Services: []string{"web"}}}); err != nil {
		t.Fatal(err)
	}
	lease := e.state.Sessions[w.ID].Lease
	if _, err := e.call(ctx, Request{Name: "session_release", Args: Args{Workspace: w.ID}, Lease: lease}); err == nil {
		t.Fatal("anonymous request released Alice's session")
	}
	if _, err := e.call(ctx, Request{Name: "session_release", Args: Args{Workspace: w.ID}, Lease: lease, Thread: "Bob"}); err == nil {
		t.Fatal("Bob released Alice's session")
	}
	if e.state.Sessions[w.ID].Lease != lease {
		t.Fatal("changed lease")
	}
}

func TestSeparateServiceReservations(t *testing.T) {
	c := Config{data: t.TempDir(), idle: time.Minute, success: time.Minute, contended: time.Minute, Repositories: map[string]Repository{"web": {}, "api": {}}}
	e, err := openEngine(c)
	if err != nil {
		t.Fatal(err)
	}
	defer checkClose(t, e.db)
	a := createWorkspace(t, e, "web")
	b := createWorkspace(t, e, "backend")
	acquire := func(w Workspace, service string) error {
		ctx, cancel := context.WithTimeout(context.Background(), 350*time.Millisecond)
		defer cancel()
		_, err := e.call(ctx, Request{Name: "session_acquire", Thread: w.Thread, Args: Args{Workspace: w.ID, Services: []string{service}}})
		return err
	}
	if err := acquire(a, "web"); err != nil {
		t.Fatal(err)
	}
	if err := acquire(b, "api"); err != nil {
		t.Fatalf("independent API blocked: %v", err)
	}
	if err := acquire(b, "web"); err != context.DeadlineExceeded {
		t.Fatalf("same service should wait, got %v", err)
	}
}

func TestWorkspaceStatusRefresh(t *testing.T) {
	dir := t.TempDir()
	cfg := Config{data: t.TempDir(), idle: time.Minute, Repositories: map[string]Repository{
		"api": {Dir: "api", Tools: map[string]Tool{
			"launch": {Action: "start", Description: "Start API", Command: "echo online > state"},
			"probe":  {Action: "status", Description: "Probe API", Command: "touch probed\ngrep online state"},
			"output": {Action: "logs", Description: "Read API logs", Command: "cat state"},
			"halt":   {Action: "stop", Description: "Stop API", Command: "echo offline > state"},
		}},
	}}
	if err := cfg.validate(); err != nil {
		t.Fatal(err)
	}
	e, err := openEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer checkClose(t, e.db)
	w := createWorkspace(t, e, "api development")
	w.Edits["api"] = dir
	e.record(w)
	call := func(name string, args Args) any {
		t.Helper()
		v, err := e.call(t.Context(), Request{Name: name, Thread: w.Thread, Args: args})
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	status := func(refresh bool) State {
		t.Helper()
		var s State
		if err := json.Unmarshal(call("workspace_status", Args{Refresh: refresh}).(json.RawMessage), &s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	if _, err := e.call(t.Context(), Request{Name: "session_acquire", Thread: w.Thread, Args: Args{Workspace: w.ID, Start: []string{"launch"}}}); err == nil {
		t.Fatal("reservation accepted a startup command")
	}
	args := Args{Workspace: w.ID}
	call("launch", args)
	recorded := status(false)
	if recorded.Sessions[w.ID].Started["api"] != "launch" || recorded.Running != nil {
		t.Fatal(recorded)
	}
	if _, err := os.Stat(filepath.Join(dir, "probed")); !os.IsNotExist(err) {
		t.Fatal("default status ran a live probe")
	}
	if probe := status(true).Running[w.ID]["api"]; !probe.Running || probe.Detail != "online" {
		t.Fatal(probe)
	}
	if err := os.WriteFile(filepath.Join(dir, "state"), []byte("offline"), 0600); err != nil {
		t.Fatal(err)
	}
	if live := status(true); live.Running[w.ID]["api"].Running || live.Sessions[w.ID] == nil {
		t.Fatal("failed probe must preserve ownership", live)
	}
	if output := call("output", args); output != "offline" {
		t.Fatal(output)
	}
	if _, err := e.call(t.Context(), Request{Name: "halt", Thread: w.Thread, Args: args, Lease: e.state.Sessions[w.ID].Lease}); err != nil {
		t.Fatal(err)
	}
	if len(status(true).Sessions) != 0 {
		t.Fatal("configured stop retained reservation")
	}
}

func TestQueuedExpansionDoesNotBlockUnrelatedWork(t *testing.T) {
	e, err := openEngine(Config{data: t.TempDir(), idle: time.Hour, success: time.Minute, contended: time.Minute,
		Repositories: map[string]Repository{"web": {}, "api": {}, "jobs": {}}})
	if err != nil {
		t.Fatal(err)
	}
	defer checkClose(t, e.db)
	a, b, c := createWorkspace(t, e, "web"), createWorkspace(t, e, "backend"), createWorkspace(t, e, "other")
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	acquire := func(w Workspace, names ...string) error {
		_, err := e.call(ctx, Request{Name: "session_acquire", Thread: w.Thread, Args: Args{Workspace: w.ID, Services: names}})
		return err
	}
	if err := acquire(a, "web"); err != nil {
		t.Fatal(err)
	}
	if err := acquire(b, "api"); err != nil {
		t.Fatal(err)
	}
	lease := e.state.Sessions[b.ID].Lease
	result := make(chan error, 1)
	go func() { result <- acquire(a, "web", "api") }()
	for {
		snapshot, err := e.call(ctx, Request{Name: "workspace_status", Thread: a.Thread})
		if err != nil {
			t.Fatal(err)
		}
		var s State
		if err := json.Unmarshal(snapshot.(json.RawMessage), &s); err != nil {
			t.Fatal(err)
		}
		if len(s.Queue) > 0 {
			if !slices.Equal(s.Queue[0].BlockedBy, []string{b.ID}) || s.Sessions[b.ID].Lease != "" {
				t.Fatalf("bad status: %+v", s)
			}
			break
		}
		if ctx.Err() != nil {
			t.Fatal("expansion never queued")
		}
		time.Sleep(time.Millisecond)
	}
	if err := acquire(c, "jobs"); err != nil {
		t.Fatalf("jobs blocked behind E2E: %v", err)
	}
	select {
	case <-result:
		t.Fatal("granted before API release")
	default:
	}
	if _, err := e.call(ctx, Request{Name: "session_release", Thread: b.Thread, Args: Args{Workspace: b.ID}, Lease: lease}); err != nil {
		t.Fatal(err)
	}
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(e.state.Sessions[a.ID].Services, []string{"web", "api"}) || e.state.Sessions[c.ID] == nil {
		t.Fatal("handoff lost independent reservations")
	}
}

func TestServiceStartupIsVisibleDuringTest(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	root := t.TempDir()
	e, err := openEngine(Config{data: root, idle: time.Minute,
		Repositories: map[string]Repository{"api": {Dir: "api"}},
		Tools: map[string]Tool{
			"api_start": {Repository: "api", Action: "start", Command: `touch starting
while [ ! -f ready ]
do
 sleep 0.05
done`},
			"integration": {Repository: "api", Action: "test", Command: `touch verifying
while [ ! -f finish ]
do
 sleep 0.05
done`},
		}})
	if err != nil {
		t.Fatal(err)
	}
	defer checkClose(t, e.db)
	w := createWorkspace(t, e, "developer")
	w.Edits["api"] = root
	e.record(w)
	done := make(chan error, 1)
	go func() {
		_, err := e.call(ctx, Request{Name: "integration", Thread: w.Thread, Args: Args{Workspace: w.ID, Start: []string{"api_start"}}})
		done <- err
	}()
	defer func() {
		if t.Failed() {
			cancel()
		}
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	for _, phase := range []struct{ file, expected, next string }{{"starting", "api", "ready"}, {"verifying", "", "finish"}} {
		for {
			if _, err := os.Stat(filepath.Join(root, phase.file)); err == nil {
				break
			}
			if ctx.Err() != nil {
				t.Fatal(phase.file, ctx.Err())
			}
			time.Sleep(10 * time.Millisecond)
		}
		data, err := e.call(ctx, Request{Name: "workspace_status", Thread: w.Thread})
		if err != nil {
			t.Fatal(err)
		}
		var current State
		if err = json.Unmarshal(data.(json.RawMessage), &current); err != nil {
			t.Fatal(err)
		}
		active := current.Sessions[w.ID].Active
		if active == nil || active.Starting != phase.expected || active.Action != "integration" {
			t.Fatalf("phase %s: %+v", phase.file, active)
		}
		if err = os.WriteFile(filepath.Join(root, phase.next), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
}
