package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type evalClient struct {
	session   *mcp.ClientSession
	workspace string
}

func (c *evalClient) connect(log string) {
	cmd := exec.Command(path("localdev"), "mcp", "--config", path("config.json"), "--data-home", path("data"))
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "LOCALDEV_THREAD=", "LOCALDEV_RESTRICTED=", "LOCALDEV_MCP_LOG="+log)
	c.session = connectMCP(cmd)
}

func grader() *evalClient {
	c := new(evalClient)
	c.connect("")
	return c
}

func (c *evalClient) attach(workspace string) {
	c.workspace = workspace
	c.call("workspace_attach")
}

func (c *evalClient) status() state {
	var result struct{ Data state }
	must(json.Unmarshal([]byte(c.call("workspace_status")), &result))
	return result.Data
}

func (c *evalClient) close() {
	if c.session != nil {
		must(c.session.Close())
		c.session = nil
	}
}

func (c *evalClient) call(tool string, args ...string) string {
	params := map[string]any{}
	if len(args) > 0 {
		must(json.Unmarshal([]byte(args[0]), &params))
	}
	return c.invoke(tool, params)
}

func (c *evalClient) invoke(tool string, params map[string]any) string {
	if c.workspace != "" {
		params["workspace"] = c.workspace
	}
	r := callMCP(c.session, tool, params)
	require(!r.Failed, tool+" failed: "+r.Output)
	return r.Output
}

func (c *evalClient) reject(tool string, params map[string]any) {
	r := callMCP(c.session, tool, params)
	var result struct{ Error string }
	must(json.Unmarshal([]byte(r.Output), &result))
	require(r.Failed && result.Error != "", "unexpectedly allowed "+tool)
}

func (c *evalClient) create(name string) {
	var w struct {
		Data struct{ ID, Name, Thread string }
	}
	must(json.Unmarshal([]byte(c.call("workspace_create", fmt.Sprintf(`{"name":%q}`, name))), &w))
	require(w.Data.Name == name && w.Data.ID != "" && w.Data.Thread == "", "missing named workspace")
	c.workspace = w.Data.ID
}

func (c *evalClient) verifyTools() {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	names := map[string]string{}
	for tool, err := range c.session.Tools(ctx, nil) {
		must(err)
		names[tool.Name] = tool.Description
	}
	for _, repo := range spec.Repositories {
		for name, raw := range repo.Tools {
			var tool struct{ Description string }
			must(json.Unmarshal(raw, &tool))
			require(names[name] != "" && names[name] == tool.Description, "missing configured MCP tool or description: "+name)
		}
	}
	for _, name := range []string{"workspace_create", "workspace_list", "workspace_attach", "workspace_detach", "session_acquire", "session_release", "queue_status", "queue_cancel", "operation_status"} {
		require(!configuredTool(name) && names[name] != "", "missing built-in "+name)
	}
}

type operationResult struct {
	ID                               string `json:"operationId"`
	Workspace, Status, Error, Output string
	BlockedBy                        []string
	Position                         int
}

func operation(raw string) operationResult {
	var envelope struct{ Data operationResult }
	must(json.Unmarshal([]byte(raw), &envelope))
	require(envelope.Data.ID != "", "missing operation ID")
	return envelope.Data
}

func (c *evalClient) checkCancellation(owner *evalClient) string {
	before := stack(owner.workspace).identities()
	c.reject("workspace_attach", map[string]any{"workspace": owner.workspace})
	c.reject("session_release", map[string]any{"workspace": owner.workspace})
	queued := operation(c.call("session_acquire", `{"async":true,"services":["api"]}`))
	require(queued.Status == "queued" && queued.Position == 1 && slices.Equal(queued.BlockedBy, []string{owner.workspace}), "reservation should be blocked by API owner")
	c.call("api_unit_test")
	owner.reject("queue_cancel", map[string]any{"operationId": queued.ID})
	query := fmt.Sprintf(`{"operationId":%q}`, queued.ID)
	cancelled := operation(c.call("queue_cancel", query))
	require(cancelled.Status == "cancelled" && cancelled.ID == queued.ID, "failed to withdraw reservation")
	require(operation(c.call("operation_status", query)).Status == "cancelled", "cancellation not retained")
	require(before == stack(owner.workspace).identities(), "unexpected API restart")
	fmt.Println("Foreign takeover, release and cancellation rejected. Owner containers unchanged after cancellation.")
	return queued.ID
}

func (c *evalClient) resume(webDir string) {
	c.close()
	c.connect(path("smoke.mcp"))
	var list struct {
		Data struct{ Workspaces []struct{ ID string } }
	}
	must(json.Unmarshal([]byte(c.call("workspace_list")), &list))
	require(slices.ContainsFunc(list.Data.Workspaces, func(w struct{ ID string }) bool { return w.ID == c.workspace }), "workspace missing after disconnect")
	var attached struct {
		Data struct {
			ID    string
			Edits map[string]string
		}
	}
	must(json.Unmarshal([]byte(c.call("workspace_attach")), &attached))
	require(attached.Data.ID == c.workspace && attached.Data.Edits["web"] == webDir, "lost worktree across connections")
}
