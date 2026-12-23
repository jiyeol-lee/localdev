package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"time"
)

type Config struct {
	Root           string
	WorktreePrefix string
	Repositories   map[string]Repository
	Tools          map[string]Tool
	Scheduler      struct {
		Idle      string
		Failure   string
		Success   string
		Contended string
		Claim     string
		Abandon   string
	}
	CopyImage                                         string
	data, path, digest                                string
	idle, failure, success, contended, claim, abandon time.Duration
}
type Repository struct {
	Dir           string
	DefaultBranch string
	Compose       string
	Volumes       map[string]Volume
	Tools         map[string]Tool
	BeforeCreate  string
	AfterCreate   string
}
type Volume struct{ Strategy, Source string }
type Tool struct {
	Description, Command, Repository string
	Action                           string
	Foreground                       bool
	Env                              map[string]string
	Exclusive                        bool
}
type Args struct {
	Label       string   `json:"name,omitempty" jsonschema:"Human-readable task name for workspace_create. To continue existing work use workspace_attach."`
	Workspace   string   `json:"workspace,omitempty" jsonschema:"Workspace ID returned by workspace_create"`
	Repository  string   `json:"repository,omitempty" jsonschema:"Repository to edit or inspect"`
	Services    []string `json:"services,omitempty" jsonschema:"Repository keys to reserve together with session_acquire. No processes are started."`
	Start       []string `json:"start,omitempty" jsonschema:"Configured start tools to reserve together and run in order before a test."`
	Volume      string   `json:"volume,omitempty" jsonschema:"Configured volume name"`
	Confirm     string   `json:"confirm,omitempty" jsonschema:"Cleanup plan token, only after user approval"`
	Refresh     bool     `json:"refresh,omitempty" jsonschema:"Use with workspace_status to check live service and container state."`
	Async       bool     `json:"async,omitempty" jsonschema:"Return an operation ID immediately for service starts, reservations and test actions."`
	OperationID string   `json:"operationId,omitempty" jsonschema:"The ID returned by an asynchronous submission."`
}
type Request struct {
	Name string `json:"tool"`
	Args
	Digest, Thread, Lease string
	Client                client
}
type Result struct {
	Data  any    `json:"data,omitempty"`
	Error string `json:"error,omitempty"`
}

var volumeSource = regexp.MustCompile("^[a-zA-Z0-9][a-zA-Z0-9_.-]*$")
var names = regexp.MustCompile("^[a-z][a-z0-9_-]{0,55}$")
var builtins = map[string]string{
	"queue_status":      "Inspect queued or ready requests in this workspace. Poll with operationId to renew interest.",
	"queue_cancel":      "Withdraw a pending operation by operationId. Running work cannot be cancelled.",
	"operation_status":  "Retrieve asynchronous progress, errors or output with operationId. Omit it to list workspace operations.",
	"daemon_stop":       "Stop an idle daemon after releasing services. A later tool call starts it again.",
	"catalog":           "Inspect available services, repositories and volume policies before choosing what to run.",
	"workspace_create":  "Create and attach a new named workspace before editing or testing. Save its ID. Use workspace_attach to resume.",
	"workspace_list":    "Discover named workspaces, edit paths, attachment and last activity.",
	"workspace_attach":  "Resume a workspace by its ID. A second live client cannot take control.",
	"workspace_detach":  "Leave an idle workspace available to another client after releasing services.",
	"workspace_status":  "Inspect workspaces, service ownership and the queue. Set refresh to true to probe running services and containers.",
	"worktree_create":   "Select a repository for editing in this workspace. Creates a worktree from the repository’s local default branch and runs setup hooks.",
	"workspace_doctor":  "Inspect workspace paths, uncommitted edits, Docker resources and cleanup eligibility.",
	"workspace_cleanup": "Preview removal for a workspace. Repeat with confirm token only after user approval. Branches are retained.",
	"volume_prepare":    "Prepare a volume by repository and its local Compose volume key.",
	"session_acquire":   "Reserve the named services atomically, without starting them.",
	"session_continue":  "Extend this workspace’s debugging hold. Cannot reset the contention cap.",
	"session_release":   "Stop only this workspace’s services and release its reservations.",
}

func (c Config) catalog() any {
	tools := map[string]any{}
	for n, t := range c.Tools {
		tools[n] = map[string]any{"description": t.Description, "repository": t.Repository, "action": t.Action}
	}
	repos := map[string]any{}
	for name, r := range c.Repositories {
		repos[name] = map[string]any{"dir": r.Dir, "defaultBranch": r.DefaultBranch, "compose": r.Compose, "volumes": r.Volumes}
	}
	return map[string]any{"repositories": repos, "tools": tools}
}

func keys[M ~map[string]V, V any](m M) []string { return slices.Sorted(maps.Keys(m)) }
func hash(b []byte) string                      { return fmt.Sprintf("%x", sha256.Sum256(b)) }
func strict(b []byte, v any) error {
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		return err
	}
	if d.Decode(new(any)) != io.EOF {
		return errors.New("unexpected trailing JSON")
	}
	return nil
}

// located names the file a decode error came from. A syntax error also gets
// the line and column of the byte the decoder rejected.
func located(path string, src []byte, err error) error {
	var syntax *json.SyntaxError
	if !errors.As(err, &syntax) {
		return fmt.Errorf("%s: %w", path, err)
	}
	head := src[:min(max(int(syntax.Offset)-1, 0), len(src))]
	line := bytes.Count(head, []byte("\n")) + 1
	column := len(head) - bytes.LastIndexByte(head, '\n')
	return fmt.Errorf("%s:%d:%d: %w", path, line, column, err)
}

// standardJSON blanks the comments and trailing commas of a JSONC document.
// Every other byte keeps its offset, so decode errors point at the source.
func standardJSON(src []byte) []byte {
	out := slices.Clone(src)
	comma := -1
	for i := 0; i < len(out); i++ {
		switch c := out[i]; {
		case c == '"':
			for i++; i < len(out) && out[i] != '"'; i++ {
				if out[i] == '\\' {
					i++
				}
			}
			comma = -1
		case c == '/' && bytes.HasPrefix(out[i:], []byte("//")):
			for ; i < len(out) && out[i] != '\n'; i++ {
				out[i] = ' '
			}
		case c == '/' && bytes.HasPrefix(out[i:], []byte("/*")):
			length := bytes.Index(out[i+2:], []byte("*/"))
			if length < 0 {
				return out
			}
			for end := i + length + 4; i < end; i++ {
				if out[i] != '\n' {
					out[i] = ' '
				}
			}
			i--
		case c == ',':
			comma = i
		case c == '}' || c == ']':
			if comma >= 0 {
				out[comma] = ' '
			}
			comma = -1
		case c != ' ' && c != '\t' && c != '\n' && c != '\r':
			comma = -1
		}
	}
	return out
}

// defaultConfig finds the one configuration file in the user's config directory.
func defaultConfig(home string) (string, error) {
	dir := os.Getenv("XDG_CONFIG_HOME")
	if dir == "" {
		dir = filepath.Join(home, ".config")
	}
	candidates := []string{filepath.Join(dir, "localdev", "config.json"), filepath.Join(dir, "localdev", "config.jsonc")}
	var found []string
	for _, path := range candidates {
		if _, err := os.Stat(path); err == nil {
			found = append(found, path)
		} else if !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
	}
	switch len(found) {
	case 0:
		return "", fmt.Errorf("no configuration at %s or %s. Create one or pass --config: %w", candidates[0], candidates[1], fs.ErrNotExist)
	case 1:
		return found[0], nil
	}
	return "", fmt.Errorf("both %s and %s exist. Remove one or pass --config", candidates[0], candidates[1])
}

// load reads the configuration at path, or the default one when path is empty.
func load(path string) (Config, error) {
	var c Config
	home, err := os.UserHomeDir()
	if err != nil {
		return c, err
	}
	if path == "" {
		if path, err = defaultConfig(home); err != nil {
			return c, err
		}
	}
	if path, err = filepath.Abs(path); err != nil {
		return c, err
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return c, err
	}
	document := raw
	if filepath.Ext(path) == ".jsonc" {
		document = standardJSON(raw)
	}
	if err = strict(document, &c); err != nil {
		return c, located(path, document, err)
	}
	data := os.Getenv("XDG_DATA_HOME")
	if data == "" {
		data = filepath.Join(home, ".local", "share")
	}
	c.data = filepath.Join(data, "localdev")
	c.path = path
	personalPath := filepath.Join(filepath.Dir(path), "personal.json")
	personal, err := os.ReadFile(personalPath)
	if err == nil {
		var p struct{ Root, WorktreePrefix string }
		if err = strict(personal, &p); err != nil {
			return c, located(personalPath, personal, err)
		}
		if p.Root != "" {
			c.Root = p.Root
		}
		if p.WorktreePrefix != "" {
			c.WorktreePrefix = p.WorktreePrefix
		}
	} else if !os.IsNotExist(err) {
		return c, err
	}
	if !filepath.IsAbs(c.Root) {
		c.Root = filepath.Join(filepath.Dir(path), c.Root)
	}
	if c.CopyImage == "" {
		c.CopyImage = "alpine:latest"
	}
	c.digest = hash(append(append(raw, personal...), []byte(c.Root+"\x00"+c.data)...))
	return c, c.validate()
}
func (c *Config) validate() error {
	if c.WorktreePrefix == "" {
		c.WorktreePrefix = "localdev/"
	} else if err := exec.Command("git", "check-ref-format", "--branch", c.WorktreePrefix+"0").Run(); err != nil {
		return fmt.Errorf("check worktreePrefix %q: %w", c.WorktreePrefix, err)
	}
	s := c.Scheduler
	for _, v := range []struct {
		raw      string
		dest     *time.Duration
		fallback time.Duration
	}{
		{s.Claim, &c.claim, 3 * time.Minute}, {s.Abandon, &c.abandon, 30 * time.Minute}, {s.Idle, &c.idle, 15 * time.Minute}, {s.Failure, &c.failure, 3 * time.Minute}, {s.Success, &c.success, time.Minute}, {s.Contended, &c.contended, 5 * time.Minute}} {
		*v.dest = v.fallback
		if v.raw != "" {
			d, e := time.ParseDuration(v.raw)
			if e != nil || d <= 0 {
				return fmt.Errorf("invalid duration %q", v.raw)
			}
			*v.dest = d
		}
	}
	if c.Tools == nil {
		c.Tools = map[string]Tool{}
	}
	for n, r := range c.Repositories {
		for name, t := range r.Tools {
			if _, ok := c.Tools[name]; ok || t.Repository != "" {
				return fmt.Errorf("duplicate or ambiguous tool %s", name)
			}
			t.Repository = n
			c.Tools[name] = t
		}
	}
	for n, r := range c.Repositories {
		if r.Compose != "" && !filepath.IsLocal(r.Compose) {
			return fmt.Errorf("invalid compose path for %s", n)
		}
		if !names.MatchString(n) || !filepath.IsLocal(r.Dir) {
			return fmt.Errorf("invalid repository %q", n)
		}
		if r.DefaultBranch == "" {
			r.DefaultBranch = "main"
			c.Repositories[n] = r
		} else if err := exec.Command("git", "check-ref-format", "--branch", r.DefaultBranch).Run(); err != nil {
			return fmt.Errorf("check defaultBranch %q for %s: %w", r.DefaultBranch, n, err)
		}
		for key, v := range r.Volumes {
			empty := v.Strategy == "empty" && v.Source == ""
			clone := v.Strategy == "clone" && volumeSource.MatchString(v.Source)
			if !names.MatchString(key) || !empty && !clone {
				return fmt.Errorf("invalid volume %s.%s", n, key)
			}
		}
	}
	for n, t := range c.Tools {
		if !names.MatchString(n) || builtins[n] != "" || t.Description == "" || t.Repository != "" && c.Repositories[t.Repository].Dir == "" {
			return fmt.Errorf("invalid tool %s", n)
		}
		if t.Foreground && (t.Action != "start" || c.Repositories[t.Repository].Compose != "") {
			return fmt.Errorf("invalid foreground tool %s", n)
		}
		if t.Command == "" && t.Action != "stop" && t.Action != "logs" && t.Action != "status" {
			return fmt.Errorf("missing command for %s", n)
		}
		switch t.Action {
		case "", "test":
		case "start", "stop", "logs", "status":
			if t.Repository == "" {
				return fmt.Errorf("%s needs a repository", n)
			}
			if t.Action != "start" && c.action(t.Repository, t.Action) != n {
				return fmt.Errorf("multiple %s tools for %s", t.Action, t.Repository)
			}
			if t.Action == "start" {
				for _, a := range []string{"stop", "status", "logs"} {
					k := c.action(t.Repository, a)
					if k == "" || (!t.Foreground && c.Tools[k].Command == "") {
						return fmt.Errorf("%s needs a %s tool", n, a)
					}
				}
			}
		default:
			return fmt.Errorf("unknown action for %s", n)
		}
	}
	return nil
}
func (c Config) action(repo, action string) string {
	for _, name := range keys(c.Tools) {
		t := c.Tools[name]
		if t.Repository == repo && t.Action == action {
			return name
		}
	}
	return ""
}
