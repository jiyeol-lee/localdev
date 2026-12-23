package main

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"
)

type Operation struct {
	ID        string     `json:"operationId"`
	Workspace string     `json:"workspace"`
	Tool      string     `json:"tool"`
	Services  []string   `json:"services"`
	Start     []string   `json:"start,omitempty"`
	Reserved  []string   `json:"reserved,omitempty"`
	Status    string     `json:"status"`
	Created   time.Time  `json:"created"`
	Expires   *time.Time `json:"expires,omitempty"`
	Started   *time.Time `json:"started,omitempty"`
	Finished  *time.Time `json:"finished,omitempty"`
	Output    string     `json:"output,omitempty"`
	Error     string     `json:"error,omitempty"`
}

func (o *Operation) end(state, message string) {
	now := time.Now()
	o.Status, o.Error, o.Expires, o.Finished = state, message, nil, &now
}

func (e *Engine) restoreOperations() {
	// Only asynchronous tickets have a caller-independent lifetime.
	e.state.Queue = slices.DeleteFunc(e.state.Queue, func(q *Ticket) bool {
		o := e.state.Operations[q.OperationID]
		return o == nil || o.Status != "queued"
	})
	for _, o := range e.state.Operations {
		switch o.Status {
		case "starting", "running", "ready":
			o.end("interrupted", "daemon restarted. Inspect the workspace before retrying")
		}
	}
}

func (e *Engine) queued(ws string) bool {
	for _, q := range e.state.Queue {
		if q.Workspace == ws && q.OperationID != "" {
			return true
		}
	}
	return false
}

func (e *Engine) submit(q *Ticket, starts []string) (any, error) {
	if s := e.state.Sessions[q.Workspace]; s != nil && s.Offer != "" && (q.Action == "session_acquire" || !intersect(q.Services, e.state.Operations[s.Offer].Reserved)) {
		return nil, errors.New("claim or release the ready reservation first")
	}
	q.OperationID = id()
	expires := q.Since.Add(e.c.abandon)
	o := &Operation{ID: q.OperationID, Workspace: q.Workspace, Tool: q.Action, Start: starts, Services: q.Services, Created: q.Since, Expires: &expires, Status: "queued"}
	e.state.Operations[o.ID] = o
	e.state.Queue = append(e.state.Queue, q)
	e.deadline()
	e.save()
	return snapshot(e.describe(o))
}

type progress struct {
	*Operation
	Position  int      `json:"position,omitempty"`
	BlockedBy []string `json:"blockedBy,omitempty"`
}

func (e *Engine) describe(o *Operation) progress {
	p := progress{Operation: o}
	if o.Status == "queued" {
		p.Position = 1
		for _, q := range e.state.Queue {
			if q.OperationID == o.ID {
				p.BlockedBy = q.BlockedBy
				break
			}
			if q.Exclusive || e.c.Tools[o.Tool].Exclusive || intersect(q.Services, o.Services) {
				p.Position++
			}
		}
	}
	return p
}

func (e *Engine) removeTicket(id string) {
	e.state.Queue = slices.DeleteFunc(e.state.Queue, func(q *Ticket) bool { return q.OperationID == id })
	e.deadline()
}

func (e *Engine) operationCall(r Request) (any, error) {
	if r.OperationID == "" && r.Name != "queue_cancel" {
		list := []progress{}
		for _, key := range keys(e.state.Operations) {
			o := e.state.Operations[key]
			if o.Workspace == r.Workspace && (r.Name == "operation_status" || o.Status == "queued" || o.Status == "ready") {
				list = append(list, e.describe(o))
			}
		}
		slices.SortFunc(list, func(a, b progress) int { return a.Created.Compare(b.Created) })
		return snapshot(map[string]any{"operations": list})
	}
	o := e.state.Operations[r.OperationID]
	if o == nil || o.Workspace != r.Workspace {
		return nil, errors.New("unknown workspace operation")
	}
	if r.Name == "queue_cancel" {
		if o.Status != "queued" {
			return nil, errors.New("only queued operations can be cancelled")
		}
		o.end("cancelled", "")
		e.removeTicket(o.ID)
		e.save()
	} else if o.Status == "queued" {
		if time.Now().Before(*o.Expires) {
			expires := time.Now().Add(e.c.abandon)
			o.Expires = &expires
		} else {
			o.end("expired", "")
			e.removeTicket(o.ID)
		}
		e.save()
	}
	return snapshot(e.describe(o))
}

// Copy mutable state before releasing the scheduler lock to the RPC encoder.
func snapshot(v any) (json.RawMessage, error) {
	return json.Marshal(v)
}

func (e *Engine) dispatch(ctx context.Context) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.stopping || ctx.Err() != nil {
		return
	}
	for _, q := range slices.Clone(e.state.Queue) {
		o := e.state.Operations[q.OperationID]
		if o == nil {
			continue
		}
		now := time.Now()
		if !now.Before(*o.Expires) {
			o.end("expired", "")
			e.removeTicket(o.ID)
			e.save()
			continue
		}
		if e.busy[q.Workspace] || !e.turn(q, now) {
			continue
		}
		// The reaper must finish stopping a previous owner before we grant its services.
		if len(q.BlockedBy) > 0 {
			continue
		}
		held := e.state.Sessions[q.Workspace]
		if q.Action == "session_acquire" {
			for _, n := range q.Services {
				if held == nil || !slices.Contains(held.Services, n) {
					o.Reserved = append(o.Reserved, n)
				}
			}
		}
		s := e.grant(q)
		e.removeTicket(o.ID)
		o.Started = &now
		o.Expires = nil
		if q.Action == "session_acquire" {
			if len(o.Reserved) == 0 {
				o.end("succeeded", "")
			} else {
				until := now.Add(e.c.claim)
				s.Offer = o.ID
				o.Status = "ready"
				o.Expires = &until
			}
			e.completeLocked(s, false)
			continue
		}
		o.Status = "running"
		if len(o.Start) > 0 {
			o.Status = "starting"
		}
		e.busy[q.Workspace] = true
		e.save()
		e.workers.Add(1)
		go e.background(ctx, e.state.Workspaces[q.Workspace], s, q, o)
	}
}

func (e *Engine) background(ctx context.Context, w Workspace, s *Stack, q *Ticket, o *Operation) {
	defer e.workers.Done()
	output, err := e.execute(ctx, w, s, q, o.Start)
	e.mu.Lock()
	defer e.mu.Unlock()
	o.Output = output
	switch {
	case ctx.Err() != nil:
		o.end("interrupted", "daemon stopped during execution")
	case err != nil:
		o.end("failed", err.Error())
	default:
		o.end("succeeded", "")
	}
	delete(e.busy, w.ID)
	w.Updated = time.Now()
	e.state.Workspaces[w.ID] = w
	e.completeLocked(s, err != nil)
}
