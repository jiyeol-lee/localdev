package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"
)

type LiveService struct {
	Tool    string
	Running bool
	Detail  string
}

func toolEnv(t Tool) []string {
	var env []string
	for k, v := range t.Env {
		env = append(env, k+"="+v)
	}
	return env
}
func logPath(w Workspace, repo string) string { return filepath.Join(w.Path, repo+".log") }

type process struct {
	pipe io.WriteCloser
	done chan error
	dir  string
}

// The supervisor's stdin closes even if the daemon dies unexpectedly.
func supervise(cmd *exec.Cmd) error {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	eof := make(chan struct{})
	go func() {
		if _, err := io.Copy(io.Discard, os.Stdin); err != nil {
			fmt.Fprintln(os.Stderr, err)
		}
		close(eof)
	}()
	select {
	case err := <-done:
		return err
	case <-eof:
		group := -cmd.Process.Pid
		if err := syscall.Kill(group, syscall.SIGTERM); err != nil && !errors.Is(err, syscall.ESRCH) {
			return err
		}
		select {
		case <-done:
			return nil
		case <-time.After(4 * time.Second):
			if err := syscall.Kill(group, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
				return err
			}
			<-done
			return nil
		}
	}
}

func (e *Engine) host(w Workspace, repo string) *process {
	k := logPath(w, repo)
	value, ok := e.hosts.Load(k)
	if !ok {
		return nil
	}
	p := value.(*process)
	select {
	case <-p.done:
		e.hosts.CompareAndDelete(k, p)
		return nil
	default:
		return p
	}
}

func (e *Engine) launch(w Workspace, t Tool, dir string) error {
	bin, err := os.Executable()
	if err != nil {
		return err
	}
	log := logPath(w, t.Repository)
	f, err := os.OpenFile(log, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer closeLogged(f)
	cmd := childProcess(context.Background(), bin, supervisorRole, "/usr/bin/env", "bash", "-ec", "exec "+t.Command)
	cmd.Env = append(append(os.Environ(), e.environment(w, t.Repository, dir)...), toolEnv(t)...)
	cmd.Dir = dir
	cmd.Stdout = f
	cmd.Stderr = f
	pipe, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	if err = cmd.Start(); err != nil {
		closeLogged(pipe)
		return err
	}
	p := &process{pipe: pipe, done: make(chan error, 1), dir: dir}
	e.hosts.Store(log, p)
	go func() { p.done <- cmd.Wait(); close(p.done) }()
	return nil
}
func (e *Engine) probe(ctx context.Context, w Workspace, repo string, tool string) LiveService {
	v := LiveService{Tool: tool}
	if tool == "" {
		v.Detail = "reserved"
		return v
	}
	if e.c.Tools[tool].Foreground && e.host(w, repo) == nil {
		v.Detail = "process exited"
		return v
	}
	status := e.c.Tools[e.c.action(repo, "status")]
	if status.Command != "" {
		ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		info, err := e.run(ctx, w, status)
		if err != nil {
			v.Detail = err.Error()
			return v
		}
		v.Detail = info
	}
	v.Running = true
	return v
}
func (e *Engine) inspect(ctx context.Context, w Workspace, t Tool) (any, error) {
	if t.Action == "logs" {
		if t.Command != "" {
			return e.run(ctx, w, t)
		}
		return command(ctx, "", nil, "tail", "-n", "100", logPath(w, t.Repository))
	}
	e.mu.Lock()
	var name string
	if s := e.state.Sessions[w.ID]; s != nil {
		name = s.Started[t.Repository]
	}
	e.mu.Unlock()
	return e.probe(ctx, w, t.Repository, name), nil
}
func (e *Engine) status(ctx context.Context, r Request) (any, error) {
	snapshot := e.state
	snapshot.Operations = nil
	raw, err := json.Marshal(snapshot)
	e.mu.Unlock()
	if err != nil {
		return nil, err
	}
	var state State
	if err = json.Unmarshal(raw, &state); err != nil {
		return nil, err
	}
	state.Running = map[string]map[string]LiveService{}
	for id, s := range state.Sessions {
		w := state.Workspaces[id]
		s.Lease = ""
		if !r.Refresh {
			continue
		}
		state.Running[id] = map[string]LiveService{}
		for _, n := range s.Services {
			state.Running[id][n] = e.probe(ctx, w, n, s.Started[n])
		}
	}
	if r.Refresh && e.c.hasDocker() {
		state.Containers, err = containers(ctx, state.Workspaces)
		if err != nil {
			state.DockerError = err.Error()
		}
	}
	b, err := json.Marshal(state)
	return json.RawMessage(b), err
}

func (e *Engine) stopOne(w Workspace, n string) error {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	stop := e.c.Tools[e.c.action(n, "stop")]
	if stop.Command != "" {
		if _, err := e.run(ctx, w, stop); err != nil {
			return err
		}
	}
	if p := e.host(w, n); p != nil {
		if err := p.pipe.Close(); err != nil {
			return err
		}
		select {
		case err := <-p.done:
			if err != nil {
				return err
			}
		case <-ctx.Done():
			return ctx.Err()
		}
		e.hosts.Delete(logPath(w, n))
	}
	return nil
}

func (e *Engine) startTool(ctx context.Context, w Workspace, s *Stack, name string) (string, error) {
	t := e.c.Tools[name]
	n := t.Repository
	if err := os.MkdirAll(w.Path, 0700); err != nil {
		return "", err
	}
	dir, err := e.source(ctx, w, n)
	if err != nil {
		return "", err
	}
	previous := s.Started[n]
	if previous != "" {
		if previous == name && t.Foreground {
			if p := e.host(w, n); p != nil && p.dir == dir && e.probe(ctx, w, n, previous).Running {
				return "already running", nil
			}
		}
		if t.Foreground || previous != name {
			if err = e.stopOne(w, n); err != nil {
				return "", err
			}
		}
	}
	if e.c.Repositories[n].Compose != "" {
		if err = e.prepareCompose(ctx, w, n, dir); err != nil {
			return "", err
		}
	} else {
		for _, key := range keys(e.c.Repositories[n].Volumes) {
			if _, err = e.volume(ctx, w.ID, n, key); err != nil {
				return "", err
			}
		}
	}
	e.mu.Lock()
	s.Started[n] = name
	e.save()
	e.mu.Unlock()
	if !t.Foreground {
		return e.run(ctx, w, t)
	}
	if err = e.launch(w, t, dir); err != nil {
		return "", err
	}
	deadline := time.Now().Add(20 * time.Second)
	for {
		status := e.probe(ctx, w, n, name)
		if status.Running {
			return status.Detail, nil
		}
		if ctx.Err() != nil || time.Now().After(deadline) || e.host(w, n) == nil {
			stopErr := e.stopOne(w, n)
			return "", errors.Join(fmt.Errorf("%s failed: %s. Check %s_logs", name, status.Detail, n), stopErr)
		}
		time.Sleep(150 * time.Millisecond)
	}
}
