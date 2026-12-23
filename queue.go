package main

import (
	"context"
	"errors"
	"slices"
	"time"
)

func intersect(a, b []string) bool {
	for _, v := range a {
		if slices.Contains(b, v) {
			return true
		}
	}
	return false
}
func (s *Stack) blocks(q *Ticket) bool {
	return s.Owner != q.Workspace && (s.Exclusive || q.Exclusive || intersect(s.Services, q.Services))
}

func (e *Engine) deadline() {
	for _, s := range e.state.Sessions {
		if op := e.state.Operations[s.Offer]; op != nil {
			s.Until = *op.Expires
			continue
		}
		s.Until = s.LastEnd.Add(e.c.idle)
		var since time.Time
		for _, q := range e.state.Queue {
			if s.blocks(q) {
				since = q.Since
				break
			}
		}
		if since.IsZero() {
			s.Deadline = time.Time{}
			continue
		}
		if s.Deadline.IsZero() {
			s.Deadline = since.Add(e.c.contended)
		}
		hold := e.c.success
		if s.Failed {
			hold = e.c.failure
		}
		s.Until = s.LastEnd.Add(hold)
		if s.Deadline.Before(s.Until) {
			s.Until = s.Deadline
		}
	}
	for _, q := range e.state.Queue {
		q.BlockedBy = nil
		for _, s := range e.state.Sessions {
			if s.blocks(q) {
				q.BlockedBy = append(q.BlockedBy, s.Owner)
			}
		}
	}
}
func (e *Engine) turn(q *Ticket, now time.Time) bool {
	for _, s := range e.state.Sessions {
		if s.Owner == q.Workspace && s.Active != nil {
			return false
		}
		if s.blocks(q) && (s.Active != nil || now.Before(s.Until) || s.Problem != "") {
			return false
		}
	}
	own := e.state.Sessions[q.Workspace]
	for _, prior := range e.state.Queue {
		if prior == q {
			break
		}
		if !prior.Exclusive && !q.Exclusive && !intersect(prior.Services, q.Services) {
			continue
		}
		// While the hold is valid, an owner may retry work it already holds.
		if own == nil || !now.Before(own.Until) || !own.blocks(prior) {
			return false
		}
		for _, n := range q.Services {
			if !slices.Contains(own.Services, n) {
				return false
			}
		}
	}
	return true
}

// reserve is entered and returned with mu locked. A request holds no new
// resources while waiting for the complete selection to become available.
func (e *Engine) reserve(ctx context.Context, q *Ticket) (*Stack, error) {
	e.state.Queue = append(e.state.Queue, q)
	e.deadline()
	e.save()
	defer func() {
		e.state.Queue = slices.DeleteFunc(e.state.Queue, func(t *Ticket) bool { return t == q })
		e.deadline()
		e.save()
	}()
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if e.turn(q, time.Now()) {
			var expired *Stack
			for _, s := range e.state.Sessions {
				if s.blocks(q) {
					expired = s
					break
				}
			}
			if expired != nil {
				if err := e.releaseLocked(expired, e.expiredServices(expired), "handoff"); err != nil {
					return nil, err
				}
				continue
			}
			return e.grant(q), nil
		}
		e.mu.Unlock()
		select {
		case <-ctx.Done():
		case <-time.After(100 * time.Millisecond):
		}
		e.mu.Lock()
	}
}

func (e *Engine) grant(q *Ticket) *Stack {
	s := e.state.Sessions[q.Workspace]
	if s == nil {
		s = &Stack{Owner: q.Workspace, Lease: id(), Started: map[string]string{}}
		e.state.Sessions[q.Workspace] = s
	}
	for _, n := range q.Services {
		if !slices.Contains(s.Services, n) {
			s.Services = append(s.Services, n)
		}
	}
	s.Exclusive = s.Exclusive || q.Exclusive
	s.Active = q

	if op := e.state.Operations[s.Offer]; op != nil && intersect(q.Services, op.Services) {
		op.end("succeeded", "")
		s.Offer = ""
	}
	return s
}

func (e *Engine) finish(s *Stack, failed bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.completeLocked(s, failed)
}
func (e *Engine) completeLocked(s *Stack, failed bool) {
	s.Active = nil
	s.Failed = failed
	s.LastEnd = time.Now()
	e.deadline()
	e.save()
}

func (e *Engine) expiredServices(s *Stack) []string {
	if op := e.state.Operations[s.Offer]; op != nil {
		return op.Reserved
	}
	if s.Deadline.IsZero() || s.Exclusive {
		return s.Services
	}
	var release []string
	for _, q := range e.state.Queue {
		if !s.blocks(q) {
			continue
		}
		if q.Exclusive {
			return s.Services
		}
		for _, n := range s.Services {
			if slices.Contains(q.Services, n) && !slices.Contains(release, n) {
				release = append(release, n)
			}
		}
	}
	return release
}

func (e *Engine) releaseLocked(s *Stack, names []string, reason string) error {
	names = slices.Clone(names)
	for _, n := range names {
		if !slices.Contains(s.Services, n) {
			return errors.New("service is not owned by this workspace")
		}
	}
	if op := e.state.Operations[s.Offer]; op != nil && intersect(names, op.Reserved) {
		status := "cancelled"
		if reason == "handoff" || reason == "idle_stop" {
			status = "expired"
		}
		op.end(status, "")
		s.Offer = ""
	}
	s.Active = &Ticket{Workspace: s.Owner, Action: reason, Since: time.Now(), Services: names}
	e.save()
	w := e.state.Workspaces[s.Owner]
	defer func() { s.Active = nil; e.deadline(); e.save() }()
	for _, n := range names {
		if s.Started[n] != "" {
			e.mu.Unlock()
			err := e.stopOne(w, n)
			e.mu.Lock()
			if err != nil {
				s.Problem = err.Error()
				return err
			}
			delete(s.Started, n)
		}
		s.Services = slices.DeleteFunc(s.Services, func(v string) bool { return v == n })
	}
	s.Problem = ""
	if len(s.Services) == 0 {
		delete(e.state.Sessions, s.Owner)
	}
	return nil
}

func (e *Engine) reap() {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, owner := range keys(e.state.Sessions) {
		s := e.state.Sessions[owner]
		if s != nil && s.Active == nil && !time.Now().Before(s.Until) {
			if err := e.releaseLocked(s, e.expiredServices(s), "idle_stop"); err != nil {
				e.state.Problem = err.Error()
			}
		}
	}
}
