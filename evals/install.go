package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

func verifyInstall() {
	// Only the isolated installer process inherits this profile. Never inherit a
	// harness-specific config override pointing at the developer's actual home.
	binPath := os.Getenv("PATH")
	os.Clearenv()
	for k, v := range map[string]string{
		"PATH": binPath, "HOME": root, "TMPDIR": root, "XDG_DATA_HOME": path("data"),
		"XDG_CONFIG_HOME": path(".config"), "XDG_CACHE_HOME": path("cache"),
		"CODEX_HOME": path(".codex"), "CLAUDE_CONFIG_DIR": path(".claude"),
	} {
		must(os.Setenv(k, v))
	}
	const sentinel = "preserve_existing"
	profiles := map[string]string{
		".codex/config.toml": `[mcp_servers.preserve_existing]
command = "/bin/echo"
`,
		".claude/.claude.json":           `{"mcpServers":{"preserve_existing":{"command":"/bin/echo"}}}`,
		".gemini/config/mcp_config.json": `{"mcpServers":{"preserve_existing":{"command":"/bin/echo"}}}`,
		".config/opencode/opencode.json": `{"mcp":{"servers":{"preserve_existing":{"type":"local","command":["/bin/echo"]}}}}`,
	}
	for file, raw := range profiles {
		target := path(file)
		must(os.MkdirAll(filepath.Dir(target), 0700))
		write(target, raw)
	}
	write(path("config.json"), `{"tools":{"identify":{"description":"Show the selected workspace","command":"echo $LOCALDEV_WORKSPACE_ID"}}}`)
	for range 2 {
		result := run("./localdev", "install", "--all", "--config", path("config.json"))
		for _, name := range []string{"codex", "claude", "antigravity", "opencode"} {
			require(strings.Contains(result, name+" registered"), "registration failed: "+name)
		}
	}
	for file := range profiles {
		raw := read(path(file))
		require(strings.Contains(raw, sentinel) && strings.Contains(raw, path("config.json")), "missing registration or lost existing settings: "+file)
	}
	write(path("other.json"), "{}")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path("localdev"), "install", "codex", path("other.json"))
	cmd.Dir = root
	out, err := cmd.CombinedOutput()
	require(err != nil && strings.Contains(string(out), "different localdev registration"), "conflicting registration was not rejected")
	var c evalClient
	c.connect(path("smoke.mcp"))
	defer c.close()
	defer c.call("daemon_stop")
	report := run("./localdev", "doctor", "--config", path("config.json"))
	write(path("doctor.txt"), report+"\n")
	require(strings.Contains(report, "Daemon connected") && strings.Count(report, " registered") == 4, "doctor failed: "+report)
	seen := map[string]bool{}
	for tool, err := range c.session.Tools(ctx, nil) {
		must(err)
		seen[tool.Name] = true
	}
	require(seen["session_release"] && seen["workspace_status"] && seen["identify"], "missing coordination or configured tools")
	for _, name := range []string{"api_start", "api_test", "service_start", "service_stop", "service_status", "service_logs"} {
		require(!seen[name], "unexpected built-in "+name)
	}
	c.create("Verify installation")
	var result struct{ Data string }
	must(json.Unmarshal([]byte(c.call("identify")), &result))
	require(result.Data == c.workspace, "configured tool used another workspace")
	fmt.Println("PASS: four isolated CLI registrations, repeat install, conflict protection, doctor and tool discovery")
}
