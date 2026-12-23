package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDevelopmentPolicy(t *testing.T) {
	root := t.TempDir()
	cfg := filepath.Join(root, "config.json")
	write := func(name, body string) {
		if err := os.WriteFile(name, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(cfg, `{"tools":{"check":{"description":"test","command":"echo $LOCALDEV_WORKSPACE_ID"}}}`)
	write(filepath.Join(root, "personal.json"), `{"root":"dev"}`)
	t.Setenv("XDG_DATA_HOME", root)
	c, err := load(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if c.Root != filepath.Join(root, "dev") || c.data != filepath.Join(root, "localdev") {
		t.Fatal(c)
	}
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("HOME", root)
	c, err = load(cfg)
	if err != nil || c.data != filepath.Join(root, ".local", "share", "localdev") {
		t.Fatal(c, err)
	}
	if got := c.socket(); got != filepath.Join(root, ".local", "share", "localdev", "daemon.sock") {
		t.Fatalf("unexpected socket path %q", got)
	}
}

func TestWorktreeHookAndCleanup(t *testing.T) {
	const shared = `"worktreePrefix":"team/task-",`
	for _, tc := range []struct{ name, settings, personal, wantPrefix string }{
		{"default prefix", "", "", "localdev/"},
		{"custom prefix", shared, "", "team/task-"},
		{"personal prefix", shared, `{"worktreePrefix":"mine/"}`, "mine/"},
		{"empty personal prefix", shared, `{"worktreePrefix":""}`, "team/task-"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			testWorktreeHookAndCleanup(t, tc.settings, tc.personal, tc.wantPrefix)
		})
	}
}

func TestPersonalWorktreePrefixIsValidated(t *testing.T) {
	dir := t.TempDir()
	for name, body := range map[string]string{"config.json": `{}`, "personal.json": `{"worktreePrefix":"bad..name/"}`} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	// Git's branch-name validator must be what rejects it, not the JSON decoder.
	var rejected *exec.ExitError
	if c, err := load(filepath.Join(dir, "config.json")); !errors.As(err, &rejected) {
		t.Fatalf("personal worktreePrefix %q: %v", c.WorktreePrefix, err)
	}
}

func testWorktreeHookAndCleanup(t *testing.T, settings, personal, wantPrefix string) {
	t.Helper()
	ctx := context.Background()
	root := t.TempDir()
	source := filepath.Join(root, "source")
	if err := os.Mkdir(source, 0700); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"init", "-b", "main"}, {"-c", "user.name=Test", "-c", "user.email=t@localhost", "-c", "commit.gpgsign=false", "commit", "--allow-empty", "-m", "base"}} {
		if _, err := git(ctx, source, args...); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("XDG_DATA_HOME", root)
	cfg := filepath.Join(root, "config.json")
	body := `{` + settings + `"root":".","repositories":{"repo":{
		"dir":"source",
		"beforeCreate":"test ! -e \"$LOCALDEV_WORKTREE_DIR\"\ntest -f ready\necho local >> \"$LOCALDEV_WORKSPACE_DIR/input\"",
		"afterCreate":"test -f .git\ntest -f \"$LOCALDEV_SOURCE_DIR/allow\"\ncat \"$LOCALDEV_WORKSPACE_DIR/input\" >> note"
	}}}`
	if err := os.WriteFile(cfg, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	if personal != "" {
		if err := os.WriteFile(filepath.Join(root, "personal.json"), []byte(personal), 0600); err != nil {
			t.Fatal(err)
		}
	}
	c, err := load(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(c.data, 0700); err != nil {
		t.Fatal(err)
	}
	e, err := openEngine(c)
	if err != nil {
		t.Fatal(err)
	}
	defer checkClose(t, e.db)
	w := createWorkspace(t, e, "bugfix")
	call := func(n, token string) (any, error) {
		return e.call(ctx, Request{Name: n, Thread: w.Thread, Digest: c.digest, Args: Args{Workspace: w.ID, Repository: "repo", Confirm: token}})
	}
	var exit *exec.ExitError
	if _, err := call("worktree_create", ""); !errors.As(err, &exit) {
		t.Fatalf("expected beforeCreate failure, got %v", err)
	}
	if _, err := os.Stat(filepath.Join(w.Path, "repos", "repo")); !os.IsNotExist(err) {
		t.Fatal("worktree created before the precondition passed")
	}
	if err := os.WriteFile(filepath.Join(source, "ready"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := call("worktree_create", ""); !errors.As(err, &exit) {
		t.Fatalf("expected afterCreate failure, got %v", err)
	}
	if err := os.WriteFile(filepath.Join(source, "allow"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := call("worktree_create", ""); err != nil {
		t.Fatal(err)
	}
	result, err := call("worktree_create", "")
	if err != nil {
		t.Fatal(err)
	}
	dir := result.(Workspace).Edits["repo"]
	branch, err := git(ctx, dir, "branch", "--show-current")
	if err != nil || branch != wantPrefix+w.ID {
		t.Fatalf("branch = %q, want %q, error = %v", branch, wantPrefix+w.ID, err)
	}
	file := filepath.Join(dir, "note")
	if b, err := os.ReadFile(file); err != nil || string(b) != "local\n" {
		t.Fatal(err, string(b))
	}
	if _, err = os.Stat(filepath.Join(source, "note")); !os.IsNotExist(err) {
		t.Fatal("main touched")
	}
	if _, err = call("workspace_cleanup", ""); err == nil {
		t.Fatal("dirty checkout accepted")
	}
	if err = os.Remove(file); err != nil {
		t.Fatal(err)
	}
	plan, err := call("workspace_cleanup", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = call("workspace_cleanup", "wrong"); err == nil {
		t.Fatal("invalid token accepted")
	}
	if _, err = call("workspace_cleanup", plan.(Report).Confirm); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(w.Path); !os.IsNotExist(err) {
		t.Fatal("worktree survived cleanup")
	}
}

func initRepository(t *testing.T, dir, branch string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"init", "-b", branch}, {"-c", "user.name=Test", "-c", "user.email=t@localhost", "-c", "commit.gpgsign=false", "commit", "--allow-empty", "-m", "base"}} {
		if _, err := git(t.Context(), dir, args...); err != nil {
			t.Fatal(err)
		}
	}
}

func TestHooksAndCommandsRunInBash(t *testing.T) {
	root := t.TempDir()
	initRepository(t, filepath.Join(root, "source"), "main")
	t.Setenv("XDG_DATA_HOME", root)
	cfg := filepath.Join(root, "config.json")
	// Process substitution is a syntax error in POSIX sh, including bash started as sh.
	body := `{"root":".","repositories":{"repo":{
		"dir":"source",
		"beforeCreate":"cat <(echo before) > \"$LOCALDEV_WORKSPACE_DIR/before\"",
		"afterCreate":"cat <(echo after) > \"$LOCALDEV_WORKSPACE_DIR/after\"",
		"tools":{"substitute":{"description":"Print through process substitution","command":"cat <(echo tool)"}}
	}}}`
	if err := os.WriteFile(cfg, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	c, err := load(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(c.data, 0700); err != nil {
		t.Fatal(err)
	}
	e, err := openEngine(c)
	if err != nil {
		t.Fatal(err)
	}
	defer checkClose(t, e.db)
	w := createWorkspace(t, e, "bash")
	call := func(name string, args Args) any {
		t.Helper()
		args.Workspace = w.ID
		v, err := e.call(t.Context(), Request{Name: name, Thread: w.Thread, Digest: c.digest, Args: args})
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	call("worktree_create", Args{Repository: "repo"})
	for _, hook := range []string{"before", "after"} {
		if b, err := os.ReadFile(filepath.Join(w.Path, hook)); err != nil || string(b) != hook+"\n" {
			t.Fatalf("%sCreate output = %q, error = %v", hook, b, err)
		}
	}
	if got := call("substitute", Args{}); got != "tool" {
		t.Fatalf("tool output = %v", got)
	}
}

func TestDefaultBranch(t *testing.T) {
	for _, tc := range []struct{ name, setting, branch, other string }{
		{"configured", `"defaultBranch":"trunk",`, "trunk", "main"},
		{"default", "", "main", "trunk"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			root := t.TempDir()
			source := filepath.Join(root, "source")
			initRepository(t, source, tc.branch)
			checkout := func(args ...string) {
				t.Helper()
				if _, err := git(ctx, source, append([]string{"checkout", "-q"}, args...)...); err != nil {
					t.Fatal(err)
				}
			}
			// The other branch holds a different commit, so a wrong base would show.
			checkout("-b", tc.other)
			if _, err := git(ctx, source, "-c", "user.name=Test", "-c", "user.email=t@localhost", "-c", "commit.gpgsign=false", "commit", "--allow-empty", "-m", "other"); err != nil {
				t.Fatal(err)
			}
			checkout(tc.branch)
			want, err := git(ctx, source, "rev-parse", "HEAD")
			if err != nil {
				t.Fatal(err)
			}
			t.Setenv("XDG_DATA_HOME", root)
			cfg := filepath.Join(root, "config.json")
			body := `{"root":".","repositories":{"repo":{` + tc.setting + `"dir":"source","tools":{"check":{"description":"Use the shared checkout","command":"echo ok"}}}}}`
			if err := os.WriteFile(cfg, []byte(body), 0600); err != nil {
				t.Fatal(err)
			}
			c, err := load(cfg)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(c.data, 0700); err != nil {
				t.Fatal(err)
			}
			e, err := openEngine(c)
			if err != nil {
				t.Fatal(err)
			}
			defer checkClose(t, e.db)
			w := createWorkspace(t, e, "branch")
			call := func(name string) (any, error) {
				return e.call(ctx, Request{Name: name, Thread: w.Thread, Digest: c.digest, Args: Args{Workspace: w.ID, Repository: "repo"}})
			}
			if got, err := call("check"); err != nil || got != "ok" {
				t.Fatalf("shared checkout on %s: output = %v, error = %v", tc.branch, got, err)
			}
			checkout(tc.other)
			wantErr := fmt.Sprintf("repo needs clean %s or worktree_create", tc.branch)
			if _, err := call("check"); err == nil || err.Error() != wantErr {
				t.Fatalf("shared checkout on %s: error = %v, want %q", tc.other, err, wantErr)
			}
			result, err := call("worktree_create")
			if err != nil {
				t.Fatal(err)
			}
			got, err := git(ctx, result.(Workspace).Edits["repo"], "rev-parse", "HEAD")
			if err != nil || got != want {
				t.Fatalf("worktree base = %q, want %s at %q, error = %v", got, tc.branch, want, err)
			}
		})
	}
}

func TestInjectedVariablesCarryLocaldevPrefix(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "source")
	initRepository(t, source, "main")
	t.Setenv("XDG_DATA_HOME", root)
	// A developer's own variables with these generic names must reach the command untouched.
	generic := []string{"WORKSPACE_ID", "WORKSPACE_DIR", "WORKTREE_DIR", "SOURCE_DIR", "REPO_DIR", "ARTIFACTS", "CONTAINER_PREFIX", "WORKSPACE_NETWORK", "VOLUME_cache", "SERVICE_LOG"}
	for _, name := range generic {
		t.Setenv(name, "mine")
	}
	cfg := filepath.Join(root, "config.json")
	body := `{"root":".","repositories":{"repo":{"dir":"source","volumes":{"cache":{"strategy":"empty"}},"tools":{"show":{"description":"Print the environment","command":"env"}}}}}`
	if err := os.WriteFile(cfg, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	c, err := load(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(c.data, 0700); err != nil {
		t.Fatal(err)
	}
	e, err := openEngine(c)
	if err != nil {
		t.Fatal(err)
	}
	defer checkClose(t, e.db)
	w := createWorkspace(t, e, "environment")
	out, err := e.call(t.Context(), Request{Name: "show", Thread: w.Thread, Digest: c.digest, Args: Args{Workspace: w.ID}})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for line := range strings.SplitSeq(out.(string), "\n") {
		if name, value, ok := strings.Cut(line, "="); ok {
			got[name] = value
		}
	}
	want := map[string]string{
		"LOCALDEV_WORKSPACE_ID":      w.ID,
		"LOCALDEV_WORKSPACE_DIR":     w.Path,
		"LOCALDEV_WORKTREE_DIR":      "",
		"LOCALDEV_SOURCE_DIR":        source,
		"LOCALDEV_REPO_DIR":          source,
		"LOCALDEV_ARTIFACTS":         filepath.Join(w.Path, "build", "repo"),
		"LOCALDEV_CONTAINER_PREFIX":  "localdev-" + w.ID + "-",
		"LOCALDEV_WORKSPACE_NETWORK": "localdev-" + w.ID,
		"LOCALDEV_VOLUME_cache":      "localdev-" + w.ID + "-repo.cache",
		"LOCALDEV_SERVICE_LOG":       filepath.Join(w.Path, "repo.log"),
	}
	for _, name := range generic {
		want[name] = "mine"
	}
	for name, value := range want {
		if actual, ok := got[name]; !ok || actual != value {
			t.Errorf("%s = %q (set: %v), want %q", name, actual, ok, value)
		}
	}
}

func TestDeadlineCannotSlide(t *testing.T) {
	start := time.Now()
	waiter := &Ticket{Workspace: "B", Since: start, Services: []string{"web"}}
	e := Engine{c: Config{failure: 3 * time.Minute, contended: 5 * time.Minute}, state: State{
		Sessions: map[string]*Stack{"A": {Owner: "A", Services: []string{"web"}, Failed: true, LastEnd: start}}, Queue: []*Ticket{waiter}}}
	e.deadline()
	if e.turn(waiter, start.Add(time.Minute)) {
		t.Fatal("lost retry window")
	}
	e.state.Sessions["A"].LastEnd = start.Add(4 * time.Minute)
	e.deadline()
	if !e.turn(waiter, start.Add(5*time.Minute)) {
		t.Fatal("deadline extended")
	}
	e.state.Sessions["A"].Active = &Ticket{Workspace: "A"}
	if e.turn(waiter, start.Add(6*time.Minute)) {
		t.Fatal("running test preempted")
	}
}

func TestConfigValidation(t *testing.T) {
	dir := t.TempDir()
	cfg := filepath.Join(dir, "config.json")
	cases := []struct {
		name, body string
		valid      bool
	}{
		{"duplicate keys are local", `{"repositories":{"api":{"dir":"app","volumes":{"cache":{"strategy":"empty"}}},"worker":{"dir":"worker","volumes":{"cache":{"strategy":"clone","source":"base.cache"}}}}}`, true},
		{"invalid branch prefix", `{"worktreePrefix":"bad..name/"}`, false},
		{"custom default branch", `{"repositories":{"api":{"dir":"app","defaultBranch":"release/next"}}}`, true},
		{"invalid default branch", `{"repositories":{"api":{"dir":"app","defaultBranch":"bad..name"}}}`, false},
		{"no global fallback", `{"volumes":{"cache":{"strategy":"empty"}}}`, false},
		{"no cross-repository lookup", `{"repositories":{"api":{"dir":"app","volumes":{"pg":{"strategy":"empty"}}},"worker":{"dir":"worker","tools":{"sync":{"description":"sync","command":"true","volumes":["pg"]}}}}}`, false},
		{"ambiguous MCP tool", `{"repositories":{"api":{"dir":"app","tools":{"start":{"description":"api","command":"true"}}},"worker":{"dir":"worker","tools":{"start":{"description":"worker","command":"true"}}}}}`, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(cfg, []byte(tc.body), 0600); err != nil {
				t.Fatal(err)
			}
			if _, err := load(cfg); (err == nil) != tc.valid {
				t.Fatalf("valid=%v err=%v", tc.valid, err)
			}
		})
	}
}

func TestDefaultConfigLocation(t *testing.T) {
	body := []byte(`{"tools":{"check":{"description":"test","command":"true"}}}`)
	place := func(t *testing.T, dir string, names ...string) {
		t.Helper()
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		for _, name := range names {
			if err := os.WriteFile(filepath.Join(dir, name), body, 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, tc := range []struct {
		name  string
		files []string
		want  string
	}{
		{"json", []string{"config.json"}, "config.json"},
		{"jsonc", []string{"config.jsonc"}, "config.jsonc"},
		{"ambiguous", []string{"config.json", "config.jsonc"}, ""},
		{"missing", nil, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := t.TempDir()
			t.Setenv("XDG_CONFIG_HOME", base)
			t.Setenv("XDG_DATA_HOME", base)
			dir := filepath.Join(base, "localdev")
			place(t, dir, tc.files...)
			c, err := load("")
			if tc.want == "" {
				if err == nil {
					t.Fatalf("loaded %s", c.path)
				}
				if missing := len(tc.files) == 0; errors.Is(err, fs.ErrNotExist) != missing {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err != nil || c.path != filepath.Join(dir, tc.want) {
				t.Fatalf("path = %q, error = %v", c.path, err)
			}
		})
	}
	t.Run("home without XDG_CONFIG_HOME", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("HOME", home)
		t.Setenv("XDG_CONFIG_HOME", "")
		t.Setenv("XDG_DATA_HOME", home)
		dir := filepath.Join(home, ".config", "localdev")
		place(t, dir, "config.jsonc")
		c, err := load("")
		if err != nil || c.path != filepath.Join(dir, "config.jsonc") {
			t.Fatalf("path = %q, error = %v", c.path, err)
		}
	})
}

func TestConfigOptionOverridesDefault(t *testing.T) {
	base := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", base)
	t.Setenv("XDG_DATA_HOME", base)
	chosen := filepath.Join(base, "chosen.json")
	for _, args := range [][]string{
		{"mcp", "--config", chosen},
		{"doctor", "--config", chosen},
		{"validate", "--config", chosen},
		{"install", "claude", "--config", chosen},
	} {
		var failure *fs.PathError
		if err := run("localdev", args); !errors.As(err, &failure) || failure.Path != chosen {
			t.Errorf("%v did not read %s: %v", args, chosen, err)
		}
	}
}

func TestJSONCConfig(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_DATA_HOME", dir)
	write := func(name, body string) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	body := `{
		// A line comment with "quotes" and a brace }
		"tools": {
			/* A block comment,
			   over two lines. */
			"check": {
				"description": "keeps // and /* */ in strings, with \"escapes\"",
				"command": "curl http://localhost:9000/ # still, a command", // trailing comma
			},
		}, /* trailing commas above and here */
	}`
	c, err := load(write("config.jsonc", body))
	if err != nil {
		t.Fatal(err)
	}
	check := c.Tools["check"]
	if check.Description != `keeps // and /* */ in strings, with "escapes"` || check.Command != "curl http://localhost:9000/ # still, a command" {
		t.Fatalf("string contents changed: %+v", check)
	}
	if _, err = load(write("config.json", body)); err == nil {
		t.Fatal("comments accepted in a .json file")
	}
	for name, invalid := range map[string]string{
		"unterminated.jsonc": `{"tools": {} /* never closed }`,
		"doubled.jsonc":      `{"tools": {},,}`,
	} {
		if _, err = load(write(name, invalid)); err == nil {
			t.Fatalf("%s accepted", name)
		}
	}
}

func TestComposeRejectsForeignMountAndOwner(t *testing.T) {
	repo := Repository{Volumes: map[string]Volume{"cache": {Strategy: "empty"}}}
	for _, tc := range []struct {
		owner, volume string
		ok            bool
	}{
		{"alpha", "localdev-alpha-api.cache", true},
		{"alpha", "localdev-beta-api.cache", false},
		{"alpha", "localdev-alpha-worker.cache", false},
		{"beta", "localdev-alpha-api.cache", false},
	} {
		var model composeModel
		raw := fmt.Sprintf(`{"networks":{"shared":{"name":"localdev-alpha","external":true}},"services":{"api":{"container_name":"localdev-alpha-api","networks":{"shared":{}},"labels":{"io.localdev.workspace":%q}}},"volumes":{"cache":{"name":%q,"external":true}}}`, tc.owner, tc.volume)
		if err := json.Unmarshal([]byte(raw), &model); err != nil {
			t.Fatal(err)
		}
		if err := model.check("alpha", "api", "api", repo); (err == nil) != tc.ok {
			t.Fatalf("owner=%s volume=%s err=%v", tc.owner, tc.volume, err)
		}
	}
}

func TestWorkspaceNetwork(t *testing.T) {
	for _, tc := range []struct {
		name, mode string
		valid      bool
	}{
		{"localdev-alpha", "", true}, {"shared", "", false}, {"localdev-beta", "", false}, {"localdev-alpha", "host", false},
	} {
		raw := fmt.Sprintf(`{"services":{"api":{"container_name":"localdev-alpha-api","labels":{"io.localdev.workspace":"alpha"},"network_mode":%q,"networks":{"shared":{}}}},"networks":{"shared":{"external":true,"name":%q}}}`, tc.mode, tc.name)
		var model composeModel
		if err := json.Unmarshal([]byte(raw), &model); err != nil {
			t.Fatal(err)
		}
		if err := model.check("alpha", "api", "api", Repository{}); (err == nil) != tc.valid {
			t.Errorf("network=%s mode=%s got %v", tc.name, tc.mode, err)
		}
	}
}
