package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func checkClose(t *testing.T, resource io.Closer) {
	t.Helper()
	if err := resource.Close(); err != nil {
		t.Errorf("close %T: %v", resource, err)
	}
}

func buildLocaldev(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "localdev")
	if b, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("%s %v", b, err)
	}
	return bin
}

func TestHelpAndVersion(t *testing.T) {
	bin := buildLocaldev(t)
	dir := t.TempDir()
	t.Setenv("XDG_DATA_HOME", dir)
	run := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), bin, args...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %v: %s", args, err, out)
		}
		return string(out)
	}
	for _, flag := range []string{"-v", "--version"} {
		if got := run(flag); got != "localdev "+version+"\n" {
			t.Errorf("%s: %q", flag, got)
		}
	}
	for _, flag := range []string{"-h", "--help"} {
		help := run(flag)
		for _, text := range []string{"install", "doctor", "validate", "upgrade", "--version", "MCP"} {
			if !strings.Contains(help, text) {
				t.Errorf("missing %q in %s", text, help)
			}
		}
		for _, cmd := range []string{"mcp", "daemon", "call", "supervise"} {
			if strings.Contains(help, "localdev "+cmd+" ") {
				t.Errorf("root help advertises %s", cmd)
			}
		}
		for _, cmd := range []string{"install", "doctor", "validate", "upgrade", "mcp"} {
			if got := run(cmd, flag); !strings.HasPrefix(got, "Usage: localdev "+cmd) {
				t.Errorf("%s %s: %q", cmd, flag, got)
			}
		}
	}
	for _, name := range []string{"call", "daemon", "supervise"} {
		for _, arg := range []string{"--help", "-h", "config.json"} {
			cmd := exec.CommandContext(t.Context(), bin, name, arg)
			cmd.Dir = dir
			if out, err := cmd.CombinedOutput(); err == nil || !strings.Contains(string(out), "unknown command") {
				t.Errorf("expected rejection of %s %s: %v %s", name, arg, err, out)
			}
		}
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatalf("help and version should not initialize state: %v %v", entries, err)
	}
}

func TestValidateCommand(t *testing.T) {
	bin := buildLocaldev(t)
	data := t.TempDir()
	t.Setenv("XDG_DATA_HOME", data)
	for _, tc := range []struct {
		name, file, body, personal string
		// want is the text the report must carry, after the path of the file it names.
		wantFile, want string
		valid          bool
	}{
		{name: "valid", file: "config.json", body: `{"repositories":{"api":{"dir":"app"}}}`, personal: `{"worktreePrefix":"mine/"}`, wantFile: "config.json", want: " is valid (1 repositories, 0 tools)", valid: true},
		{name: "syntax error after a comment", file: "config.jsonc", body: "{\n  // the comment keeps its line\n  \"tools\": {},\n  oops\n}", wantFile: "config.jsonc", want: ":4:3: "},
		{name: "unknown field", file: "config.json", body: `{"tolls":{}}`, wantFile: "config.json", want: `: json: unknown field "tolls"`},
		{name: "broken rule", file: "config.json", body: `{"worktreePrefix":"bad..name/"}`, want: "worktreePrefix"},
		{name: "syntax error in personal.json", file: "config.json", body: `{}`, personal: `{"root": }`, wantFile: "personal.json", want: ":1:10: "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, tc.file)
			if err := os.WriteFile(path, []byte(tc.body), 0600); err != nil {
				t.Fatal(err)
			}
			if tc.personal != "" {
				if err := os.WriteFile(filepath.Join(dir, "personal.json"), []byte(tc.personal), 0600); err != nil {
					t.Fatal(err)
				}
			}
			out, err := exec.CommandContext(t.Context(), bin, "validate", "--config", path).CombinedOutput()
			if (err == nil) != tc.valid {
				t.Fatalf("valid = %v, error = %v: %s", tc.valid, err, out)
			}
			want := tc.want
			if tc.wantFile != "" {
				want = filepath.Join(dir, tc.wantFile) + want
			}
			if !strings.Contains(string(out), want) {
				t.Fatalf("report %q lacks %q", out, want)
			}
		})
	}
	if entries, err := os.ReadDir(data); err != nil || len(entries) != 0 {
		t.Fatalf("validate should not initialize state: %v %v", entries, err)
	}
}

func TestMCP(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_DATA_HOME", dir)
	config := filepath.Join(dir, "config.json")
	if _, err := git(t.Context(), dir, "init", "-b", "main", "api"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config, []byte(`{
		"repositories":{"api":{"dir":"api","tools":{
			"start_api":{"action":"start","foreground":true,"description":"Start API","command":"sleep 60 < <(echo $$ > \"$LOCALDEV_WORKSPACE_DIR/pid\")"},
			"api_status":{"action":"status","description":"Check API","command":"cat \"$LOCALDEV_WORKSPACE_DIR/pid\""},
			"api_logs":{"action":"logs","description":"Read logs"},
			"api_stop":{"action":"stop","description":"Stop API"}
		}}},
		"tools":{
			"long_check":{"action":"test","description":"interruptible check","command":"echo started >> starts\nsleep 2\ntouch leaked"},
			"verify":{"action":"test","description":"run check","command":"echo checked"},
			"hello":{"description":"Check selected workspace","command":"echo $LOCALDEV_WORKSPACE_ID"}
		}
	}`), 0600); err != nil {
		t.Fatal(err)
	}
	bin := buildLocaldev(t)
	data := filepath.Join(dir, "localdev")
	if err := os.MkdirAll(data, 0700); err != nil {
		t.Fatal(err)
	}
	t.Run("occupied socket without matching lock", func(t *testing.T) {
		socket := filepath.Join(data, "daemon.sock")
		listener, err := net.Listen("unix", socket)
		if err != nil {
			t.Fatal(err)
		}
		defer checkClose(t, listener)
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		if err := childProcess(ctx, bin, daemonRole, config).Run(); err == nil || ctx.Err() != nil {
			t.Fatal("daemon did not reject the occupied socket")
		}
		conn, err := net.Dial("unix", socket)
		if err != nil {
			t.Fatal(err)
		}
		checkClose(t, conn)
	})
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	d := childProcess(ctx, bin, daemonRole, config)
	d.Stderr = os.Stderr
	if err := d.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if d.ProcessState != nil {
			return
		}
		if err := d.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
			t.Error(err)
		}
		var exit *exec.ExitError
		if err := d.Wait(); err != nil && !errors.As(err, &exit) {
			t.Error(err)
		}
	}()
	for {
		if _, err := os.Stat(filepath.Join(dir, "localdev", "daemon.sock")); err == nil {
			break
		}
		if ctx.Err() != nil {
			t.Fatal(ctx.Err())
		}
		time.Sleep(time.Millisecond * 10)
	}
	var sessions []*mcp.ClientSession
	for _, name := range []string{"feature", "bugfix"} {
		client := mcp.NewClient(&mcp.Implementation{Name: name, Version: "1"}, nil)
		cmd := exec.Command(bin, "mcp", "--config", config)
		cmd.Stderr = os.Stderr
		s, err := client.Connect(ctx, &mcp.CommandTransport{Command: cmd}, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer checkClose(t, s)
		if got := s.InitializeResult().ServerInfo.Version; got != version {
			t.Fatalf("MCP version = %q, want %q", got, version)
		}
		list, err := s.ListTools(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, tool := range list.Tools {
			if tool.Name == "hello" && tool.Description == "Check selected workspace" {
				found = true
			}
		}
		if !found {
			t.Fatal("configured tool missing")
		}
		sessions = append(sessions, s)
	}
	call := func(i int, n string, args Args, dst any) {
		res, err := sessions[i].CallTool(ctx, &mcp.CallToolParams{Name: n, Arguments: args})
		if err != nil {
			t.Fatal(err)
		}
		raw := res.Content[0].(*mcp.TextContent).Text
		if res.IsError {
			t.Fatal(raw)
		}
		var envelope struct{ Data json.RawMessage }
		if json.Unmarshal([]byte(raw), &envelope) != nil || json.Unmarshal(envelope.Data, dst) != nil {
			t.Fatal(raw)
		}
	}
	var a, b Workspace
	call(0, "workspace_create", Args{Label: "feature"}, &a)
	call(1, "workspace_create", Args{Label: "bugfix"}, &b)
	if a.Path != filepath.Join(dir, "localdev", "workspaces", a.ID) {
		t.Fatalf("unexpected workspace path: %s", a.Path)
	}
	var state State
	call(1, "workspace_status", Args{}, &state)
	if a.ID == b.ID || state.Workspaces[a.ID].Name != "feature" || state.Workspaces[b.ID].Name != "bugfix" {
		t.Fatal(state)
	}
	var result string
	call(0, "hello", Args{Workspace: a.ID}, &result)
	if result != a.ID {
		t.Fatalf("wrong workspace %q", result)
	}
	var listed struct{ Workspaces []Workspace }
	call(1, "workspace_list", Args{}, &listed)
	if len(listed.Workspaces) != 2 {
		t.Fatal(listed)
	}
	reject := func(tool string) {
		res, err := sessions[1].CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: Args{Workspace: a.ID}})
		if err != nil || !res.IsError {
			t.Fatalf("foreign %s accepted: %v %v", tool, res, err)
		}
	}
	var acquired map[string]any
	call(0, "session_acquire", Args{Workspace: a.ID, Services: []string{"api"}}, &acquired)
	if _, found := acquired["lease"]; found {
		t.Fatal("exposed internal token")
	}
	var live State
	call(1, "workspace_status", Args{Refresh: true}, &live)
	if live.Running[a.ID]["api"].Detail != "reserved" || live.Sessions[a.ID].Lease != "" {
		t.Fatal(live)
	}
	reject("workspace_attach")
	reject("session_release")
	var started struct{ Output string }
	call(0, "start_api", Args{Workspace: a.ID}, &started)
	pid, err := strconv.Atoi(started.Output)
	if err != nil || pid <= 0 || syscall.Kill(pid, 0) != nil {
		t.Fatalf("foreground process not running: %q", started.Output)
	}
	var waiting progress
	call(1, "session_acquire", Args{Workspace: b.ID, Services: []string{"api"}, Async: true}, &waiting)
	if waiting.ID == "" || waiting.Status != "queued" || len(waiting.BlockedBy) != 1 || waiting.BlockedBy[0] != a.ID {
		t.Fatalf("queued result: %+v", waiting)
	}
	var list struct{ Operations []progress }
	call(1, "queue_status", Args{Workspace: b.ID}, &list)
	if len(list.Operations) != 1 || list.Operations[0].ID != waiting.ID {
		t.Fatal(list)
	}
	poll := func(id, want string) Operation {
		t.Helper()
		for {
			var o Operation
			call(1, "operation_status", Args{OperationID: id}, &o)
			if o.Status == want {
				return o
			}
			if o.Finished != nil || ctx.Err() != nil {
				t.Fatalf("want %s: %+v", want, o)
			}
			time.Sleep(40 * time.Millisecond)
		}
	}
	call(0, "session_release", Args{Workspace: a.ID}, &result)
	if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
		t.Fatalf("foreground process %d still present after release: %v", pid, err)
	}
	poll(waiting.ID, "ready")
	var check Operation
	call(1, "verify", Args{Workspace: b.ID, Async: true}, &check)
	if poll(check.ID, "succeeded").Output != "checked" {
		t.Fatal("missing test output")
	}
	call(1, "session_release", Args{Workspace: b.ID}, &result)
	call(0, "workspace_detach", Args{Workspace: a.ID}, &result)
	var resumed Workspace
	call(1, "workspace_attach", Args{Workspace: a.ID}, &resumed)
	if resumed.ID != a.ID || resumed.Name != a.Name {
		t.Fatal(resumed)
	}
	call(1, "hello", Args{Workspace: a.ID}, &result)
	if result != a.ID {
		t.Fatal(result)
	}
	call(1, "session_acquire", Args{Workspace: b.ID, Services: []string{"api"}}, &acquired)
	var interrupted Operation
	call(1, "long_check", Args{Workspace: b.ID, Async: true}, &interrupted)
	for {
		if _, err := os.Stat(filepath.Join(b.Path, "starts")); err == nil {
			break
		}
		if ctx.Err() != nil {
			t.Fatal("test command never started")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err := d.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	var exit *exec.ExitError
	if err := d.Wait(); !errors.As(err, &exit) {
		t.Fatal(err)
	}
	call(1, "workspace_attach", Args{Workspace: b.ID}, &resumed)
	poll(interrupted.ID, "interrupted")
	poll(check.ID, "succeeded")
	call(1, "daemon_stop", Args{}, &result)
	time.Sleep(2100 * time.Millisecond)
	if _, err := os.Stat(filepath.Join(b.Path, "leaked")); !os.IsNotExist(err) {
		t.Fatal("unmanaged test ran after daemon died")
	}
	if lines, err := os.ReadFile(filepath.Join(b.Path, "starts")); err != nil || string(lines) != "started\n" {
		t.Fatal("unexpected test replay", err, string(lines))
	}
}
