package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

type harness struct {
	name, bin string
	add       []string
}

var harnesses = []harness{
	{"codex", "codex", []string{"mcp", "add", "localdev", "--"}},
	{"claude", "claude", []string{"mcp", "add", "--scope", "user", "localdev", "--"}},
	{"antigravity", "agy", []string{"mcp", "add", "localdev"}},
	{"opencode", "opencode", []string{"mcp", "add", "--global", "localdev", "--"}},
}

func (h harness) registration(ctx context.Context) ([]string, error) {
	type entry struct {
		Command  string
		Args     []string
		Disabled bool
	}
	var server entry
	switch h.name {
	case "codex":
		out, err := exec.CommandContext(ctx, h.bin, "mcp", "get", "localdev", "--json").CombinedOutput()
		if err != nil {
			if strings.Contains(string(out), "No MCP server named") {
				return nil, nil
			}
			return nil, fmt.Errorf("codex mcp get: %w", err)
		}
		var conf struct {
			Transport entry
			Enabled   bool
		}
		if err = json.Unmarshal(out, &conf); err != nil {
			return nil, err
		}
		server = conf.Transport
		server.Disabled = !conf.Enabled
	case "opencode":
		out, err := exec.CommandContext(ctx, h.bin, "debug", "config", "--standalone").Output()
		if err != nil {
			return nil, fmt.Errorf("inspect OpenCode configuration: %w", err)
		}
		var docs []struct {
			Info struct {
				MCP struct {
					Servers map[string]struct {
						Command []string
						Enabled *bool
					}
				}
			}
		}
		if err = json.Unmarshal(out, &docs); err != nil {
			return nil, err
		}
		for _, doc := range docs {
			if s, ok := doc.Info.MCP.Servers["localdev"]; ok {
				if len(s.Command) == 0 || s.Enabled != nil && !*s.Enabled {
					return nil, errors.New("existing localdev entry is disabled or remote")
				}
				return s.Command, nil
			}
		}
		return nil, nil
	default:
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		file := filepath.Join(home, ".gemini", "config", "mcp_config.json")
		if h.name == "claude" {
			if dir := os.Getenv("CLAUDE_CONFIG_DIR"); dir != "" {
				home = dir
			}
			file = filepath.Join(home, ".claude.json")
		}
		raw, err := os.ReadFile(file)
		if os.IsNotExist(err) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		var conf struct{ MCPServers map[string]entry }
		if err = json.Unmarshal(raw, &conf); err != nil {
			return nil, err
		}
		var ok bool
		server, ok = conf.MCPServers["localdev"]
		if !ok {
			return nil, nil
		}
	}
	if server.Disabled || server.Command == "" {
		return nil, errors.New("existing localdev entry is disabled or remote")
	}
	return append([]string{server.Command}, server.Args...), nil
}

var errUnregistered = errors.New("not registered")

func (h harness) configure(target []string, install bool) error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	existing, err := h.registration(ctx)
	if err != nil {
		return err
	}
	if slices.Equal(existing, target) {
		return nil
	}
	if len(existing) > 0 {
		return errors.New("a different localdev registration already exists. Review it before replacing it")
	}
	if !install {
		return errUnregistered
	}
	cmd := exec.CommandContext(ctx, h.bin, append(slices.Clone(h.add), target...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("%w: %s", err, out)
	}
	existing, err = h.registration(ctx)
	if err != nil {
		return err
	}
	if !slices.Equal(existing, target) {
		return errors.New("could not verify registration")
	}
	return nil
}

func setupCommand(args []string) error {
	install := args[0] == "install"
	which, rest := "--all", args[1:]
	if install {
		if len(rest) == 0 {
			return errors.New("install requires codex, claude, antigravity, opencode or --all")
		}
		which, rest = rest[0], rest[1:]
	}
	path, _, err := options(args[0], rest)
	if err != nil {
		return err
	}
	c, err := load(path)
	if err != nil {
		return err
	}
	bin, err := os.Executable()
	if err != nil {
		return err
	}
	target := []string{bin, "mcp", "--config", c.path, "--data-home", filepath.Dir(c.data)}
	var issues []error
	if !install {
		if err = os.MkdirAll(c.data, 0700); err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		fmt.Printf("Config %s (%d repositories, %d tools)\n", c.path, len(c.Repositories), len(c.Tools))
		for _, name := range keys(c.Repositories) {
			r := c.Repositories[name]
			dir := filepath.Join(c.Root, r.Dir)
			if _, err := git(ctx, dir, "rev-parse", "--show-toplevel"); err != nil {
				issues = append(issues, fmt.Errorf("%s: %w", name, err))
			}
			if r.Compose != "" {
				if _, err := os.Stat(filepath.Join(dir, r.Compose)); err != nil {
					issues = append(issues, err)
				}
			}
		}
		for _, required := range []string{"git", "bash"} {
			if _, err := exec.LookPath(required); err != nil {
				issues = append(issues, err)
			}
		}
		if c.hasDocker() {
			for _, args := range [][]string{{"version", "--format", "{{.Server.Version}}"}, {"compose", "version"}} {
				if _, err := docker(ctx, args...); err != nil {
					issues = append(issues, err)
				}
			}
		}
		result := invoke(ctx, c, Request{Name: "workspace_status", Client: newClient()})
		if result.Error != "" {
			issues = append(issues, errors.New(result.Error))
		} else {
			fmt.Println("Daemon connected", c.socket())
		}
	}
	checked := 0
	for _, h := range harnesses {
		if which != "--all" && which != h.name {
			continue
		}
		if _, err := exec.LookPath(h.bin); err != nil {
			fmt.Println(h.name, "unavailable")
			if which != "--all" {
				return err
			}
			continue
		}
		checked++
		if err := h.configure(target, install); errors.Is(err, errUnregistered) {
			fmt.Println(h.name, err)
		} else if err != nil {
			issues = append(issues, fmt.Errorf("%s: %w", h.name, err))
		} else {
			fmt.Println(h.name, "registered")
		}
	}
	if checked == 0 && install {
		return errors.New("no matching installed harness")
	}
	return errors.Join(issues...)
}
