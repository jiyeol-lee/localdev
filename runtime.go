package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
)

func command(ctx context.Context, dir string, env []string, name string, args ...string) (string, error) {
	return runCommand(ctx, dir, env, "", name, args...)
}
func runCommand(ctx context.Context, dir string, env []string, supervisor, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Minute)
	defer cancel()
	var cmd *exec.Cmd
	if supervisor != "" {
		cmd = childProcess(ctx, supervisor, supervisorRole, append([]string{name}, args...)...)
		pipe, err := cmd.StdinPipe()
		if err != nil {
			return "", err
		}
		cmd.Cancel = pipe.Close
		cmd.WaitDelay = 6 * time.Second
	} else {
		cmd = exec.CommandContext(ctx, name, args...)
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
		cmd.WaitDelay = time.Second
	}
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), env...)
	b, err := cmd.CombinedOutput()
	if len(b) > 32768 {
		b = b[len(b)-32768:]
	}
	out := strings.TrimSpace(string(b))
	if err != nil {
		return out, fmt.Errorf("%s: %w: %s", name, err, out)
	}
	return out, nil
}
func docker(ctx context.Context, args ...string) (string, error) {
	return command(ctx, "", nil, "docker", args...)
}
func git(ctx context.Context, dir string, args ...string) (string, error) {
	return command(ctx, dir, nil, "git", args...)
}

const workspaceLabel = "io.localdev.workspace"

func networkName(w string) string { return "localdev-" + w }
func prefix(w string) string      { return networkName(w) + "-" }
func label(w string) string       { return workspaceLabel + "=" + w }
func containers(ctx context.Context, workspaces map[string]Workspace) (map[string]string, error) {
	format := fmt.Sprintf(`{{.Label %q}} {{.Names}} {{.State}}`, workspaceLabel)
	out, err := docker(ctx, "ps", "-a", "--filter", "label="+workspaceLabel, "--format", format)
	if err != nil {
		return nil, err
	}
	states := map[string]string{}
	for line := range strings.SplitSeq(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 3 && workspaces[fields[0]].ID != "" {
			states[fields[1]] = fields[2]
		}
	}
	return states, nil
}
func (e *Engine) source(ctx context.Context, w Workspace, n string) (string, error) {
	if n == "" {
		return w.Path, nil
	}
	repo, ok := e.c.Repositories[n]
	if !ok {
		return "", errors.New("unknown repository")
	}
	if edit := w.Edits[n]; edit != "" {
		return edit, nil
	}
	p := filepath.Join(e.c.Root, repo.Dir)
	branch, err := git(ctx, p, "branch", "--show-current")
	if err != nil {
		return "", err
	}
	status, err := git(ctx, p, "status", "--porcelain")
	if err != nil {
		return "", err
	}
	if branch != repo.DefaultBranch || status != "" {
		return "", fmt.Errorf("%s needs clean %s or worktree_create", n, repo.DefaultBranch)
	}
	return p, nil
}
func (e *Engine) run(ctx context.Context, w Workspace, t Tool) (string, error) {
	base := filepath.Join(w.Path, "build", t.Repository)
	if err := os.MkdirAll(base, 0700); err != nil {
		return "", err
	}
	dir, err := e.source(ctx, w, t.Repository)
	if err != nil {
		return "", err
	}
	env := append(e.environment(w, t.Repository, dir), toolEnv(t)...)
	env = append(env, "LOCALDEV_SERVICE_LOG="+logPath(w, t.Repository))
	// The shared checkout is a build input. Avoid writing relative outputs into it.
	cwd := w.Path
	if w.Edits[t.Repository] != "" || t.Action == "start" || t.Action == "stop" || t.Action == "status" || t.Action == "logs" {
		cwd = dir
	}
	return runCommand(ctx, cwd, env, e.supervisor, "/usr/bin/env", "bash", "-ec", t.Command)
}
func (e *Engine) volume(ctx context.Context, w, repo, n string) (string, error) {
	v, ok := e.c.Repositories[repo].Volumes[n]
	if !ok {
		return "", errors.New("unknown volume")
	}
	name := volumeName(w, repo, n)
	marker := filepath.Join(e.c.data, "workspaces", w, "volumes", repo+"."+n)
	filter := "label=" + label(w)
	found, err := docker(ctx, "volume", "ls", "--filter", filter, "--format", "{{.Name}}")
	if err != nil {
		return "", err
	}
	if slices.Contains(strings.Fields(found), name) {
		if _, err = os.Stat(marker); err != nil {
			return "", errors.New("incomplete volume initialization. Check workspace_doctor")
		}
		return name, nil
	}
	if _, err = os.Stat(marker); err == nil {
		return "", errors.New("previous volume missing. Inspect workspace before continuing")
	}
	all, err := docker(ctx, "volume", "ls", "--format", "{{.Name}}")
	if err != nil {
		return "", err
	}
	if slices.Contains(strings.Fields(all), name) {
		return "", errors.New("volume ownership conflict")
	}
	if v.Strategy == "clone" {
		if !slices.Contains(strings.Fields(all), v.Source) {
			return "", errors.New("clone source missing")
		}
		using, err := docker(ctx, "ps", "-q", "--filter", "volume="+v.Source)
		if err != nil {
			return "", err
		}
		if using != "" {
			return "", errors.New("stop source containers before cloning")
		}
	}
	if _, err = docker(ctx, "volume", "create", "--label", label(w), name); err != nil {
		return "", err
	}
	if v.Strategy == "clone" {
		_, err = docker(ctx, "run", "--rm", "--pull=never", "--network", "none", "--label", label(w), "--mount", "type=volume,src="+v.Source+",dst=/seed,readonly", "--mount", "type=volume,src="+name+",dst=/copy", e.c.CopyImage, "cp", "-a", "/seed/.", "/copy/")
		if err != nil {
			return "", err
		}
	}
	if err = os.MkdirAll(filepath.Dir(marker), 0700); err != nil {
		return "", err
	}
	return name, os.WriteFile(marker, []byte(v.Strategy), 0600)
}
