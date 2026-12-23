package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

func (e *Engine) record(w Workspace) {
	e.mu.Lock()
	defer e.mu.Unlock()
	w.Updated = time.Now()
	e.state.Workspaces[w.ID] = w
	e.save()
}
func (e *Engine) createWorktree(ctx context.Context, w Workspace, n string) (any, error) {
	repo, ok := e.c.Repositories[n]
	if !ok {
		return nil, errors.New("select a repository")
	}
	if w.Edits[n] == "" {
		source := filepath.Join(e.c.Root, repo.Dir)
		target := filepath.Join(w.Path, "repos", n)
		if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
			return nil, err
		}
		w.Edits = maps.Clone(w.Edits)
		w.Edits[n] = target
		if repo.BeforeCreate != "" {
			if _, err := command(ctx, source, e.environment(w, n, source), "/usr/bin/env", "bash", "-ec", repo.BeforeCreate); err != nil {
				return nil, fmt.Errorf("%s beforeCreate: %w", n, err)
			}
		}
		if _, err := git(ctx, source, "worktree", "add", "-b", e.c.WorktreePrefix+w.ID, target, repo.DefaultBranch); err != nil {
			return nil, err
		}
		if repo.AfterCreate != "" {
			w.PendingAfterCreate = append(slices.Clone(w.PendingAfterCreate), n)
		}
		e.record(w)
	}
	if i := slices.Index(w.PendingAfterCreate, n); i >= 0 {
		dir := w.Edits[n]
		if _, err := command(ctx, dir, e.environment(w, n, dir), "/usr/bin/env", "bash", "-ec", repo.AfterCreate); err != nil {
			return w, fmt.Errorf("%s afterCreate failed in %s, retry worktree_create to resume: %w", n, dir, err)
		}
		w.PendingAfterCreate = slices.Delete(slices.Clone(w.PendingAfterCreate), i, i+1)
		e.record(w)
	}
	return w, nil
}

func (e *Engine) manage(ctx context.Context, r Request, w Workspace) (any, error) {
	switch r.Name {
	case "worktree_create":
		return e.createWorktree(ctx, w, r.Repository)
	case "volume_prepare":
		return e.volume(ctx, w.ID, r.Repository, r.Volume)
	}
	return e.doctor(ctx, w, r)
}

type Report struct {
	Workspace                            Workspace
	Heads                                map[string]string
	Dirty, Containers, Volumes, Networks []string
	Confirm                              string
	Advice                               []string
}

func (e *Engine) doctor(ctx context.Context, w Workspace, r Request) (any, error) {
	p := Report{Workspace: w, Heads: map[string]string{}}
	for _, n := range keys(w.Edits) {
		dir := w.Edits[n]
		status, err := git(ctx, dir, "status", "--porcelain")
		if err != nil {
			return p, err
		}
		if status != "" {
			p.Dirty = append(p.Dirty, n)
		}
		p.Heads[n], err = git(ctx, dir, "rev-parse", "HEAD")
		if err != nil {
			return p, err
		}
	}
	if e.c.hasDocker() {
		filter := "label=" + label(w.ID)
		for _, check := range []struct {
			dest *[]string
			args []string
		}{
			{&p.Containers, []string{"ps", "-aq"}}, {&p.Volumes, []string{"volume", "ls", "-q"}}, {&p.Networks, []string{"network", "ls", "-q"}}} {
			out, err := docker(ctx, append(check.args, "--filter", filter)...)
			if err != nil {
				return p, err
			}
			*check.dest = strings.Fields(out)
		}
	}
	if r.Name == "workspace_doctor" {
		for _, repo := range w.PendingAfterCreate {
			p.Advice = append(p.Advice, "Retry worktree_create for "+repo+" to complete afterCreate.")
		}
		e.mu.Lock()
		s := e.state.Sessions[w.ID]
		active := s != nil
		started := map[string]string{}
		if active {
			started = maps.Clone(s.Started)
		}
		e.mu.Unlock()
		if active {
			p.Advice = append(p.Advice, "Release services before cleanup.")
			for n, name := range started {
				if !e.probe(ctx, w, n, name).Running {
					p.Advice = append(p.Advice, "Restart missing or stopped service "+n)
				}
			}
		}
		if len(p.Dirty) > 0 {
			p.Advice = append(p.Advice, "Commit or preserve changes before cleanup.")
		}
		if !active && len(p.Dirty) == 0 {
			p.Advice = append(p.Advice, "Review workspace_cleanup if finished. Git branches will remain.")
		}
		if time.Since(w.Updated) > 7*24*time.Hour {
			p.Advice = append(p.Advice, "No activity for seven days.")
		}
		for _, v := range p.Volumes {
			if _, err := os.Stat(filepath.Join(w.Path, "volumes", strings.TrimPrefix(v, prefix(w.ID)))); err != nil {
				p.Advice = append(p.Advice, "Volume initialization incomplete: "+v)
			}
		}
		return p, nil
	}
	if len(p.Dirty) > 0 {
		return p, errors.New("cleanup blocked by uncommitted changes")
	}
	b, err := json.Marshal(p)
	if err != nil {
		return p, err
	}
	p.Confirm = hash(b)[:16]
	if r.Confirm == "" {
		return p, nil
	}
	if r.Confirm != p.Confirm {
		return p, errors.New("plan changed. Preview again")
	}
	for _, n := range keys(w.Edits) {
		if _, err := git(ctx, filepath.Join(e.c.Root, e.c.Repositories[n].Dir), "worktree", "remove", w.Edits[n]); err != nil {
			return p, err
		}
		w.Edits = maps.Clone(w.Edits)
		delete(w.Edits, n)
		if i := slices.Index(w.PendingAfterCreate, n); i >= 0 {
			w.PendingAfterCreate = slices.Delete(slices.Clone(w.PendingAfterCreate), i, i+1)
		}
		e.record(w)
	}
	for _, batch := range []struct{ args, ids []string }{
		{[]string{"rm"}, p.Containers}, {[]string{"volume", "rm"}, p.Volumes}, {[]string{"network", "rm"}, p.Networks}} {
		if len(batch.ids) > 0 {
			if _, err := docker(ctx, append(batch.args, batch.ids...)...); err != nil {
				return p, err
			}
		}
	}
	if err := os.RemoveAll(w.Path); err != nil {
		return p, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	for key, op := range e.state.Operations {
		if op.Workspace == w.ID {
			delete(e.state.Operations, key)
		}
	}
	delete(e.state.Workspaces, w.ID)
	delete(e.attachments, w.ID)
	e.save()
	return "removed workspace. Git branches retained", nil
}
