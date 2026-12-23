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

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// A sandboxed CLI can exchange files inside its own working directory.
// Only the runner launches the SDK client and opens the daemon connection.
type reply struct {
	Output string
	Failed bool
}

func relay(args []string) error {
	if len(args) == 0 || len(args) > 2 {
		return fmt.Errorf("usage: ./dev TOOL [JSON]")
	}
	file, err := os.CreateTemp(".", ".call-")
	if err != nil {
		return err
	}
	if err = json.NewEncoder(file).Encode(args); err != nil {
		return err
	}
	if err = file.Close(); err != nil {
		return err
	}
	name := file.Name()
	if err = os.Rename(name, name+".request"); err != nil {
		return err
	}
	for until := time.Now().Add(6 * time.Minute); time.Now().Before(until); {
		b, err := os.ReadFile(name + ".response")
		if os.IsNotExist(err) {
			time.Sleep(100 * time.Millisecond)
			continue
		}
		if err != nil {
			return err
		}
		var result reply
		if err = json.Unmarshal(b, &result); err != nil {
			return err
		}
		if result.Failed {
			return fmt.Errorf("%s", result.Output)
		}
		fmt.Println(result.Output)
		return nil
	}
	return fmt.Errorf("no reply from localdev")
}
func (j *job) handle(s *mcp.ClientSession, request string) reply {
	data, err := os.ReadFile(request)
	var args []string
	if err != nil || json.Unmarshal(data, &args) != nil || len(args) < 1 || len(args) > 2 {
		return reply{"invalid request", true}
	}
	switch args[0] {
	case "catalog", "workspace_list", "workspace_attach", "workspace_detach", "queue_cancel", "queue_status", "operation_status", "workspace_create", "worktree_create", "workspace_status", "volume_prepare", "session_acquire", "session_release", "session_continue", "workspace_doctor":
	default:
		if !configuredTool(args[0]) {
			return reply{"unknown project tool", true}
		}
	}
	params := map[string]any{}
	if len(args) > 1 && json.Unmarshal([]byte(args[1]), &params) != nil {
		return reply{"invalid JSON", true}
	}
	return callMCP(s, args[0], params)
}

func callMCP(s *mcp.ClientSession, name string, params map[string]any) reply {
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Minute)
	defer cancel()
	res, err := s.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: params})
	if err != nil {
		return reply{err.Error(), true}
	}
	return reply{res.Content[0].(*mcp.TextContent).Text, res.IsError}
}
func connectMCP(cmd *exec.Cmd) *mcp.ClientSession {
	client := mcp.NewClient(&mcp.Implementation{Name: "dev", Version: "1"}, nil)
	s, err := client.Connect(context.Background(), &mcp.CommandTransport{Command: cmd}, nil)
	must(err)
	return s
}

func (j *job) serve(done, stopped chan struct{}) {
	defer close(stopped)
	s := connectMCP(exec.Command(filepath.Join(j.dir(), "mcp")))
	defer func() { must(s.Close()) }()
	for {
		select {
		case <-done:
			return
		case <-time.After(100 * time.Millisecond):
			files, err := filepath.Glob(filepath.Join(j.dir(), ".call-*.request"))
			must(err)
			for _, request := range files {
				base := strings.TrimSuffix(request, ".request")
				must(os.Rename(request, base+".received"))
				result := j.handle(s, base+".received")
				b, err := json.Marshal(result)
				must(err)
				write(base+".sending", string(b))
				must(os.Rename(base+".sending", base+".response"))
			}
		}
	}
}
