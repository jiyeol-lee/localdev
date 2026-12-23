package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

func (c Config) hasDocker() bool {
	for _, r := range c.Repositories {
		if len(r.Volumes) > 0 || r.Compose != "" {
			return true
		}
	}
	return false
}

func volumeName(id, repo, key string) string { return prefix(id) + repo + "." + key }

func (e *Engine) environment(w Workspace, repo, dir string) []string {
	r := e.c.Repositories[repo]
	env := []string{
		"LOCALDEV_WORKSPACE_ID=" + w.ID, "LOCALDEV_WORKSPACE_DIR=" + w.Path, "LOCALDEV_WORKTREE_DIR=" + w.Edits[repo],
		"LOCALDEV_SOURCE_DIR=" + filepath.Join(e.c.Root, r.Dir), "LOCALDEV_REPO_DIR=" + dir,
		"LOCALDEV_ARTIFACTS=" + filepath.Join(w.Path, "build", repo), "LOCALDEV_CONTAINER_PREFIX=" + prefix(w.ID),
		"LOCALDEV_WORKSPACE_NETWORK=" + networkName(w.ID),
	}
	// Docker Compose reads these two names itself, so they keep them.
	if r.Compose != "" {
		env = append(env, "COMPOSE_FILE="+filepath.Join(dir, r.Compose), "COMPOSE_PROJECT_NAME="+prefix(w.ID)+repo)
	}
	for key := range r.Volumes {
		env = append(env, "LOCALDEV_VOLUME_"+key+"="+volumeName(w.ID, repo, key))
	}
	return env
}

type composeModel struct {
	Networks map[string]struct {
		External bool
		Name     string
	}
	Services map[string]struct {
		Labels        map[string]string
		ContainerName string `json:"container_name"`
		NetworkMode   string `json:"network_mode"`
		Networks      map[string]json.RawMessage
	}
	Volumes map[string]struct {
		External bool
		Name     string
	}
}

func (m composeModel) check(id, repo, name string, r Repository) error {
	if m.Services[name].ContainerName != prefix(id)+name {
		return fmt.Errorf("expected Compose service %s with container_name ${LOCALDEV_CONTAINER_PREFIX}%s", name, name)
	}
	for key, network := range m.Networks {
		if !network.External || network.Name != networkName(id) {
			return fmt.Errorf("%s network %s must use the external workspace network", repo, key)
		}
	}
	for k, svc := range m.Services {
		if svc.NetworkMode != "" || len(svc.Networks) == 0 {
			return fmt.Errorf("%s.%s must join the workspace network", repo, k)
		}
		for key := range svc.Networks {
			if _, ok := m.Networks[key]; !ok {
				return fmt.Errorf("%s.%s has unknown network %s", repo, k, key)
			}
		}
		if svc.Labels[workspaceLabel] != id || !strings.HasPrefix(svc.ContainerName, prefix(id)) {
			return fmt.Errorf("%s.%s needs a workspace label and container prefix", repo, k)
		}
	}
	if len(m.Volumes) != len(r.Volumes) {
		return fmt.Errorf("%s volume keys must match its Compose file", repo)
	}
	for key := range r.Volumes {
		v := m.Volumes[key]
		if !v.External || v.Name != volumeName(id, repo, key) {
			return fmt.Errorf("%s.%s must be external and named ${LOCALDEV_VOLUME_%s}", repo, key, key)
		}
	}
	return nil
}

func (e *Engine) prepareCompose(ctx context.Context, w Workspace, repo, dir string) error {
	r := e.c.Repositories[repo]
	network := networkName(w.ID)
	existing, err := docker(ctx, "network", "ls", "--format", "{{.Name}}", "--filter", "name=^"+network+"$", "--filter", "label="+label(w.ID))
	if err != nil {
		return err
	}
	if existing != network {
		if _, err = docker(ctx, "network", "create", "--label", label(w.ID), network); err != nil {
			return err
		}
	}
	env := e.environment(w, repo, dir)
	cmd := exec.CommandContext(ctx, "docker", "compose", "config", "--format", "json")
	cmd.Env = append(os.Environ(), env...)
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		if exit, ok := err.(*exec.ExitError); ok {
			return fmt.Errorf("resolve %s: %s", r.Compose, exit.Stderr)
		}
		return err
	}
	var model composeModel
	if err = json.Unmarshal(out, &model); err != nil {
		return err
	}
	if err = model.check(w.ID, repo, repo, r); err != nil {
		return err
	}
	for _, key := range keys(r.Volumes) {
		if _, err = e.volume(ctx, w.ID, repo, key); err != nil {
			return err
		}
	}
	return nil
}
