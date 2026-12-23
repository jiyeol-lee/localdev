package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"testing"
)

func TestGraderHandoff(t *testing.T) {
	previous := root
	t.Cleanup(func() { root = previous })
	root = t.TempDir()
	t.Setenv("XDG_DATA_HOME", root)
	t.Setenv("LOCALDEV_THREAD", "inherited")
	t.Setenv("LOCALDEV_MCP_LOG", path("agent.mcp"))
	t.Setenv("LOCALDEV_RESTRICTED", "1")
	if out, err := exec.Command("go", "build", "-o", path("localdev"), "..").CombinedOutput(); err != nil {
		t.Fatalf("build localdev: %v: %s", err, out)
	}
	write(path("config.json"), `{
		"repositories":{"api":{"dir":"api"}},
		"tools":{"verify":{"action":"test","description":"Check the workspace","command":"echo $LOCALDEV_WORKSPACE_ID"}}
	}`)
	controller := grader()
	defer controller.close()
	defer controller.call("daemon_stop")
	var agent evalClient
	agent.connect(path("smoke.mcp"))
	defer agent.close()
	agent.create("handoff")
	agent.call("session_acquire", `{"services":["api"]}`)
	controller.reject("workspace_attach", map[string]any{"workspace": agent.workspace})
	controller.reject("session_release", map[string]any{"workspace": agent.workspace})
	if s, ok := controller.status().Sessions[agent.workspace]; !ok || s.Lease != "" {
		t.Fatalf("expected a reservation with no exposed lease: %+v", s)
	}
	agent.close()
	releaseSession(agent.workspace)
	if len(controller.status().Sessions) != 0 {
		t.Fatal("grader did not release the abandoned reservation")
	}
	controller.attach(agent.workspace)
	controller.invoke("session_acquire", map[string]any{"services": []string{"api"}})
	var result struct{ Data struct{ Output string } }
	if err := json.Unmarshal([]byte(controller.call("verify")), &result); err != nil || result.Data.Output != agent.workspace {
		t.Fatalf("grader ran in the wrong workspace: %s, %v", result.Data.Output, err)
	}
	controller.call("session_release")
	controller.call("workspace_detach")
	if _, err := os.Stat(path("agent.mcp")); !os.IsNotExist(err) {
		t.Fatalf("grader used the inherited agent trace: %v", err)
	}
}
