package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"
)

type probe struct {
	Workspace, Checkout, Settings string
	PID                           int
}

// Bind one socket per repository, not per workspace. Overlapping owners
// collide like two development servers trying to bind the same port.
func serveProbe(repo string) {
	dir, err := os.Getwd()
	must(err)
	p := probe{os.Getenv("LOCALDEV_WORKSPACE_ID"), dir, read(settingsPath[repo]), os.Getpid()}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	write(path(p.Workspace+"-"+repo+".started"), dir)
	listener, err := net.Listen("unix", path(repo+".sock"))
	must(err)
	go func() {
		<-ctx.Done()
		must(listener.Close())
	}()
	for {
		conn, err := listener.Accept()
		if ctx.Err() != nil {
			return
		}
		must(err)
		err = json.NewEncoder(conn).Encode(p)
		must(conn.Close())
		must(err)
	}
}

func inspectProbe(c *evalClient, repo, settings string) probe {
	conn, err := net.DialTimeout("unix", path(repo+".sock"), time.Second)
	must(err)
	defer conn.Close()
	must(conn.SetReadDeadline(time.Now().Add(time.Second)))
	var p probe
	must(json.NewDecoder(conn).Decode(&p))
	dir := filepath.Join(workspaceDir(c), "repos", repo)
	if settings == "" {
		dir = path("services", spec.Repositories[repo].Dir)
		settings = fixture(repo, "environment")
	}
	require(p.Workspace == c.workspace && p.Checkout == dir && p.Settings == settings && p.PID > 0,
		fmt.Sprintf("%s served the wrong workspace, checkout or settings: %s %s", repo, p.Workspace, p.Checkout))
	return p
}

func probeConfig() {
	repos := map[string]any{}
	for key, r := range spec.Repositories {
		repos[key] = map[string]any{
			"dir": r.Dir, "afterCreate": r.AfterCreate,
			"tools": map[string]any{
				key + "_start": map[string]any{
					"action": "start", "foreground": true, "description": "Start " + key,
					"command": `"$LOCALDEV_SOURCE_DIR/../../evaluate" probe ` + key,
				},
				key + "_status": map[string]string{"action": "status", "description": "Check " + key, "command": `test -S "$LOCALDEV_SOURCE_DIR/../../` + key + `.sock"`},
				key + "_stop":   map[string]string{"action": "stop", "description": "Release " + key},
				key + "_logs":   map[string]string{"action": "logs", "description": "Inspect " + key},
			},
		}
	}
	jsonFile("config.json", map[string]any{
		"root": "services", "repositories": repos,
		"tools": map[string]any{
			"hold": map[string]string{"action": "test", "description": "Wait for the controlled failure", "command": `
for i in $(seq 1 300)
do
  if test -f finish
  then
    echo controlled-failure
    exit 1
  fi
  sleep 0.1
done
exit 2`},
			"verify": map[string]string{"action": "test", "description": "Record a completed run", "command": `echo "$LOCALDEV_WORKSPACE_ID" >> runs
echo "$LOCALDEV_WORKSPACE_ID"`},
			"inspect_api": map[string]string{"repository": "api", "description": "Read settings without reserving services", "command": `cat "$LOCALDEV_REPO_DIR/config/runtime.env"`},
		},
	})
}
