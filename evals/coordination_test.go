package main

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestCoordination(t *testing.T) {
	dir := t.TempDir()
	for binary, pkg := range map[string]string{"localdev": "..", "evaluate": "."} {
		if out, err := exec.Command("go", "build", "-o", filepath.Join(dir, binary), pkg).CombinedOutput(); err != nil {
			t.Fatalf("build %s: %v: %s", binary, err, out)
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, filepath.Join(dir, "evaluate"), "--suite", "coordination")
	cmd.Dir = ".."
	cmd.Env = append(os.Environ(), "DOCKER_HOST=", "LOCALDEV_CHROMIUM=", "LOCALDEV_THREAD=external")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("coordination suite: %v: %s", err, out)
	}
	var report struct {
		Passed       bool
		Coordination coordinationReport
	}
	b, err := os.ReadFile(filepath.Join(dir, "report.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &report); err != nil || !report.Passed {
		t.Fatalf("invalid report: %v: %s", err, b)
	}
	r := report.Coordination
	if len(r.Workspaces) != 4 || len(r.Handoff["forecast"]) != 5 || len(r.Blockers) < 2 || len(r.Blockers[0]) != 2 || len(r.Blockers[len(r.Blockers)-1]) != 1 {
		t.Fatalf("missing multi-owner handoff evidence: %s", b)
	}
	for name, id := range r.Workspaces {
		data, err := os.ReadFile(filepath.Join(dir, "data", "localdev", "workspaces", id, "runs"))
		if err != nil || string(data) != id+"\n" {
			t.Errorf("%s: expected one run for %s, got %q: %v", name, id, data, err)
		}
	}
	for _, pattern := range []string{"*.sock", "data/localdev/daemon.sock"} {
		if matches, err := filepath.Glob(filepath.Join(dir, pattern)); err != nil || len(matches) > 0 {
			t.Errorf("expected all listeners closed: %v: %v", matches, err)
		}
	}
}
