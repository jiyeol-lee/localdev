package main

import (
	"context"
	"os"
	"testing"
	"time"
)

// The cached image and Docker daemon must both be local.
func TestDockerIsolation(t *testing.T) {
	if os.Getenv("LOCALDEV_DOCKER_TEST") != "1" {
		t.Skip("set LOCALDEV_DOCKER_TEST=1 with a local alpine:latest image")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	run := func(args ...string) string {
		out, err := docker(ctx, args...)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	seed := "test_" + id()
	const image = "alpine:latest"
	run("volume", "create", seed)
	defer func() {
		if _, err := docker(context.Background(), "volume", "rm", seed); err != nil {
			t.Error(err)
		}
	}()
	run("run", "--rm", "--pull=never", "--network", "none", "-v", seed+":/data", image, "sh", "-c", "echo seed > /data/records")
	source := t.TempDir()
	for _, args := range [][]string{{"init", "-b", "main"}, {"-c", "user.name=Test", "-c", "user.email=t@localhost", "-c", "commit.gpgsign=false", "commit", "--allow-empty", "-m", "base"}} {
		if _, err := git(ctx, source, args...); err != nil {
			t.Fatal(err)
		}
	}
	repo := Repository{Dir: ".", Volumes: map[string]Volume{"api": {Strategy: "clone", Source: seed}, "log": {Strategy: "empty"}}}
	c := Config{Root: source, data: t.TempDir(), CopyImage: image, Repositories: map[string]Repository{"a": repo, "b": repo},
		Tools: map[string]Tool{
			"start":  {Action: "start", Description: "start", Repository: "a", Command: `docker start "${LOCALDEV_CONTAINER_PREFIX}api" || docker run --pull=never --network=none --name "${LOCALDEV_CONTAINER_PREFIX}api" --label "io.localdev.workspace=$LOCALDEV_WORKSPACE_ID" -d -v "$LOCALDEV_VOLUME_api:/data" ` + image + ` sleep 180`},
			"stop":   {Action: "stop", Description: "stop", Repository: "a", Command: `docker stop -t 1 "${LOCALDEV_CONTAINER_PREFIX}api"`},
			"status": {Action: "status", Description: "status", Repository: "a", Command: `docker inspect "${LOCALDEV_CONTAINER_PREFIX}api"`},
			"logs":   {Action: "logs", Description: "logs", Repository: "a", Command: `docker logs "${LOCALDEV_CONTAINER_PREFIX}api"`},
		}}
	if err := c.validate(); err != nil {
		t.Fatal(err)
	}
	e, err := openEngine(c)
	if err != nil {
		t.Fatal(err)
	}
	defer checkClose(t, e.db)
	a := createWorkspace(t, e, "a")
	b := createWorkspace(t, e, "b")
	call := func(name string, args Args) any {
		v, err := e.call(ctx, Request{Name: name, Thread: e.state.Workspaces[args.Workspace].Thread, Args: args})
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	for _, w := range []Workspace{a, b} {
		defer func() {
			if e.state.Sessions[w.ID] != nil {
				if _, err := e.call(ctx, Request{Name: "session_release", Thread: w.Thread, Args: Args{Workspace: w.ID}, Lease: e.state.Sessions[w.ID].Lease}); err != nil {
					t.Error(err)
				}
			}
			report, err := e.call(ctx, Request{Name: "workspace_cleanup", Thread: w.Thread, Args: Args{Workspace: w.ID}})
			if err != nil {
				t.Error(err)
				return
			}
			if _, err = e.call(ctx, Request{Name: "workspace_cleanup", Thread: w.Thread, Args: Args{Workspace: w.ID, Confirm: report.(Report).Confirm}}); err != nil {
				t.Error(err)
			}
		}()
	}
	empty := call("volume_prepare", Args{Workspace: a.ID, Repository: "a", Volume: "log"}).(string)
	otherVolume := call("volume_prepare", Args{Workspace: a.ID, Repository: "b", Volume: "log"}).(string)
	if empty == otherVolume {
		t.Fatal("volume key collided across repositories")
	}
	if got := run("run", "--network", "none", "--pull=never", "--rm", "-v", empty+":/data:ro", image, "ls", "-A", "/data"); got != "" {
		t.Fatal(got)
	}
	start := func(w Workspace) string {
		call("start", Args{Workspace: w.ID})
		return run("inspect", "-f", "{{.Id}}", prefix(w.ID)+"api")
	}
	release := func(w Workspace) {
		if _, err := e.call(ctx, Request{Name: "session_release", Thread: w.Thread, Args: Args{Workspace: w.ID}, Lease: e.state.Sessions[w.ID].Lease}); err != nil {
			t.Fatal(err)
		}
	}
	first := start(a)
	run("exec", first, "sh", "-c", "echo custom >> /data/records")
	if start(a) != first {
		t.Fatal("unchanged API replaced")
	}
	release(a)
	other := start(b)
	if got := run("exec", other, "cat", "/data/records"); got != "seed" {
		t.Fatalf("B leaked %q", got)
	}
	release(b)
	if start(a) != first || run("exec", first, "cat", "/data/records") != "seed\ncustom" {
		t.Fatal("A lost container or data")
	}
	if got := run("run", "--rm", "--network", "none", "--pull=never", "-v", seed+":/data:ro", image, "cat", "/data/records"); got != "seed" {
		t.Fatal("source modified")
	}
}
