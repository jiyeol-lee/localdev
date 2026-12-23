package main

import (
	"errors"
	"os"
	"strings"
	"syscall"
)

const workflow = `Read-only research needs no workspace. Before editing or testing, create a named workspace, or list and attach to the intended existing workspace. Ask if ambiguous. Keep the workspace ID for this task. Edit only worktrees returned by worktree_create. Read catalog and use only the configured tools and services needed for the task. Never bypass coordination to stop services. Use async:true for contested reservations and tests, poll operation_status by operationId, or cancel queued work with queue_cancel. Start reserved services when ready. Keep services for related retries, then session_release. Check workspace_doctor and ask before confirming cleanup.`

type client struct {
	ID  string
	PID int
}

func newClient() client {
	return client{ID: id(), PID: os.Getpid()}
}

func (e *Engine) attached(workspace string) client {
	owner := e.attachments[workspace]
	if owner.PID > 0 && errors.Is(syscall.Kill(owner.PID, 0), syscall.ESRCH) {
		delete(e.attachments, workspace)
		return client{}
	}
	return owner
}

func (e *Engine) authorized(r Request, w Workspace) bool {
	if r.Thread != "" {
		return r.Thread == w.Thread
	}
	return e.attached(w.ID) == r.Client
}

func (e *Engine) identify(r Request) (any, error) {
	switch r.Name {
	case "workspace_list":
		type entry struct {
			Workspace
			Attached bool
			Active   bool
		}
		list := []entry{}
		for _, key := range keys(e.state.Workspaces) {
			w := e.state.Workspaces[key]
			list = append(list, entry{w, e.attached(key).ID != "", e.state.Sessions[key] != nil || e.busy[key] || e.queued(key)})
		}
		return map[string]any{"workspaces": list}, nil
	case "workspace_create":
		if r.Thread != "" {
			return e.create(r.Thread)
		}
		name := strings.TrimSpace(r.Label)
		if name == "" {
			return nil, errors.New("provide a workspace name")
		}
		w := e.newWorkspace(name, "")
		e.attachments[w.ID] = r.Client
		return w, nil
	}
	w, ok := e.state.Workspaces[r.Workspace]
	if !ok {
		return nil, errors.New("unknown workspace")
	}
	if r.Thread != w.Thread {
		return nil, errors.New("workspace bound to a different thread")
	}
	owner := e.attached(w.ID)
	if owner.ID != "" && owner != r.Client {
		return nil, errors.New("workspace attached to another client")
	}
	if r.Name == "workspace_detach" {
		if e.queued(w.ID) || e.busy[w.ID] || e.state.Sessions[w.ID] != nil {
			return nil, errors.New("finish pending work and release services before detaching")
		}
		delete(e.attachments, w.ID)
		return "detached", nil
	}
	if r.Client.ID != "" {
		e.attachments[w.ID] = r.Client
	}
	return w, nil
}
