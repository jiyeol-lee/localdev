package main

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"path/filepath"
	"slices"
	"sync"
	"time"

	_ "github.com/mattn/go-sqlite3"
)

type Workspace struct {
	ID, Thread, Path, Name string
	Edits                  map[string]string
	PendingAfterCreate     []string `json:",omitempty"`
	Updated                time.Time
}
type Stack struct {
	Offer                    string `json:",omitempty"`
	Owner                    string
	Lease                    string `json:",omitempty"`
	Exclusive                bool
	Started                  map[string]string
	Active                   *Ticket
	Problem                  string
	Services                 []string
	LastEnd, Until, Deadline time.Time
	Failed                   bool
}
type Ticket struct {
	OperationID       string `json:",omitempty"`
	Workspace, Action string
	Starting          string `json:",omitempty"`
	Since             time.Time
	Services          []string
	Exclusive         bool
	BlockedBy         []string
}
type State struct {
	Operations  map[string]*Operation `json:",omitempty"`
	Workspaces  map[string]Workspace
	Sessions    map[string]*Stack
	Running     map[string]map[string]LiveService `json:",omitempty"`
	Queue       []*Ticket
	Problem     string
	Containers  map[string]string `json:",omitempty"`
	DockerError string            `json:",omitempty"`
}
type Engine struct {
	workers     sync.WaitGroup
	supervisor  string
	mu          sync.Mutex
	c           Config
	db          *sql.DB
	state       State
	busy        map[string]bool
	hosts       sync.Map
	attachments map[string]client
	stopping    bool
}

func id() string { var b [10]byte; rand.Read(b[:]); return hex.EncodeToString(b[:]) }
func openEngine(c Config) (*Engine, error) {
	db, err := sql.Open("sqlite3", filepath.Join(c.data, "localdev.db")+"?_journal_mode=WAL&_busy_timeout=5000")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	schema := `CREATE TABLE IF NOT EXISTS registry (
 singleton INTEGER PRIMARY KEY CHECK(singleton=1),
 config TEXT NOT NULL, state BLOB NOT NULL)`
	if _, err = db.Exec(schema); err != nil {
		return nil, err
	}
	e := &Engine{db: db, c: c, busy: map[string]bool{}, attachments: map[string]client{}, state: State{Operations: map[string]*Operation{}, Sessions: map[string]*Stack{}}}
	var digest string
	var raw []byte
	query := `SELECT config,state
 FROM registry
 WHERE singleton=1`
	err = db.QueryRow(query).Scan(&digest, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		e.state.Workspaces = map[string]Workspace{}
		e.save()
		return e, nil
	}
	if err != nil {
		return nil, err
	}
	if err = json.Unmarshal(raw, &e.state); err != nil {
		return nil, err
	}
	if digest != c.digest && len(e.state.Workspaces) > 0 {
		return nil, errors.New("config changed with existing workspaces. Restore previous config and clean up first")
	}
	e.restoreOperations()

	for _, s := range e.state.Sessions {
		s.Active = nil
		s.Offer = ""
		s.LastEnd = time.Time{}
		s.Until = time.Time{}
		s.Lease = id()
	}
	e.save()
	return e, nil
}
func (e *Engine) save() {
	data, err := json.Marshal(e.state)
	if err != nil {
		log.Fatal(err)
	}
	query := `INSERT OR REPLACE INTO registry(singleton,config,state)
 VALUES(1,?,?)`
	if _, err = e.db.Exec(query, e.c.digest, data); err != nil {
		log.Fatal("registry write failed: ", err)
	}
}
func (e *Engine) create(thread string) (Workspace, error) {
	if thread == "" {
		return Workspace{}, errors.New("provide a unique thread")
	}
	for _, w := range e.state.Workspaces {
		if w.Thread == thread {
			return w, nil
		}
	}
	return e.newWorkspace(thread, thread), nil
}
func (e *Engine) newWorkspace(name, thread string) Workspace {
	k := id()
	w := Workspace{ID: k, Name: name, Thread: thread, Path: filepath.Join(e.c.data, "workspaces", k), Edits: map[string]string{}, Updated: time.Now()}
	e.state.Workspaces[k] = w
	e.save()
	return w
}
func (e *Engine) call(ctx context.Context, r Request) (any, error) {
	if r.Client.ID == "" && r.Thread == "" {
		return nil, errors.New("missing client identity")
	}
	e.mu.Lock()
	if r.Digest != e.c.digest {
		e.mu.Unlock()
		return nil, errors.New("daemon has a different configuration")
	}
	if e.stopping {
		e.mu.Unlock()
		return nil, errors.New("daemon is stopping")
	}
	switch r.Name {
	case "daemon_stop":
		defer e.mu.Unlock()
		if len(e.state.Sessions) > 0 || len(e.busy) > 0 {
			return nil, errors.New("release services and wait for pending operations first")
		}
		e.stopping = true
		return "stopping", nil
	case "workspace_status":
		return e.status(ctx, r)
	case "catalog":
		e.mu.Unlock()
		return e.c.catalog(), nil
	case "workspace_create", "workspace_list", "workspace_attach", "workspace_detach":
		defer e.mu.Unlock()
		return e.identify(r)
	}
	t, custom := e.c.Tools[r.Name]
	if len(r.Start) > 0 && t.Action != "test" {
		e.mu.Unlock()
		return nil, errors.New("only test tools accept a start list. Use session_acquire with services to reserve repositories")
	}
	if len(r.Services) > 0 && r.Name != "session_acquire" {
		e.mu.Unlock()
		return nil, errors.New("only session_acquire accepts services. Use a configured stop tool to release one repository")
	}
	if r.Async && r.Name != "session_acquire" && t.Action != "start" && t.Action != "test" && !t.Exclusive {
		e.mu.Unlock()
		return nil, errors.New("async requires a reservation, start tool or test")
	}
	operationTool := r.Name == "queue_status" || r.Name == "queue_cancel" || r.Name == "operation_status"
	if operationTool && r.Workspace == "" && r.OperationID != "" {
		if op := e.state.Operations[r.OperationID]; op != nil {
			r.Workspace = op.Workspace
		}
	}
	if !custom && builtins[r.Name] == "" && r.Name != "_lease" {
		e.mu.Unlock()
		return nil, errors.New("unknown tool")
	}
	w, ok := e.state.Workspaces[r.Workspace]
	if ok && !e.authorized(r, w) {
		e.mu.Unlock()
		return nil, errors.New("workspace not attached to this client. Use workspace_attach to resume")
	}
	if ok && operationTool {
		defer e.mu.Unlock()
		return e.operationCall(r)
	}
	if ok && r.Name == "_lease" {
		defer e.mu.Unlock()
		if s := e.state.Sessions[w.ID]; s != nil {
			return s.Lease, nil
		}
		return nil, errors.New("no service reservation")
	}
	independent := custom && !t.Exclusive && (t.Action == "" || t.Action == "logs" || t.Action == "status")
	if e.queued(w.ID) && !independent && r.Name != "workspace_doctor" {
		e.mu.Unlock()
		return nil, errors.New("workspace has queued work. Check queue_status or queue_cancel first")
	}
	if !ok || e.busy[w.ID] {
		e.mu.Unlock()
		return nil, errors.New("workspace missing or busy. Check workspace_status")
	}
	e.busy[w.ID] = true
	defer func() {
		e.mu.Lock()
		delete(e.busy, w.ID)
		if current, ok := e.state.Workspaces[w.ID]; ok && r.Name != "workspace_cleanup" && r.Name != "workspace_doctor" {
			current.Updated = time.Now()
			e.state.Workspaces[w.ID] = current
			e.save()
		}
		e.mu.Unlock()
	}()
	switch r.Name {
	case "workspace_doctor", "workspace_cleanup", "worktree_create", "volume_prepare":
		if r.Name == "workspace_cleanup" && e.state.Sessions[w.ID] != nil {
			e.mu.Unlock()
			return nil, errors.New("release services before cleanup")
		}
		e.mu.Unlock()
		return e.manage(ctx, r, w)
	}
	if custom && !t.Exclusive && t.Action == "" {
		e.mu.Unlock()
		return e.run(ctx, w, t)
	}
	if t.Action == "status" || t.Action == "logs" {
		e.mu.Unlock()
		return e.inspect(ctx, w, t)
	}
	if r.Name == "session_release" || r.Name == "session_continue" || t.Action == "stop" {
		defer e.mu.Unlock()
		s := e.state.Sessions[w.ID]
		if s == nil || s.Active != nil || r.Lease != s.Lease {
			return nil, errors.New("stale or missing lease")
		}
		if r.Name == "session_continue" {
			s.LastEnd = time.Now()
			s.Failed = true
			e.deadline()
			e.save()
			return "extended", nil
		}
		release := s.Services
		if t.Action == "stop" {
			release = []string{t.Repository}
		}
		if err := e.releaseLocked(s, release, r.Name); err != nil {
			return nil, err
		}
		return "released", nil
	}

	starts := r.Start
	if t.Action == "start" {
		starts = []string{r.Name}
	}
	q := &Ticket{Workspace: w.ID, Action: r.Name, Since: time.Now(), Exclusive: t.Exclusive}
	if r.Name == "session_acquire" {
		q.Services = slices.Clone(r.Services)
	}
	for _, n := range q.Services {
		if _, known := e.c.Repositories[n]; !known {
			e.mu.Unlock()
			return nil, fmt.Errorf("unknown service %s", n)
		}
	}
	for _, name := range starts {
		start := e.c.Tools[name]
		if start.Action != "start" || slices.Contains(q.Services, start.Repository) {
			e.mu.Unlock()
			return nil, fmt.Errorf("unknown or duplicate start tool %s", name)
		}
		q.Services = append(q.Services, start.Repository)
	}
	if t.Action == "test" {
		if held := e.state.Sessions[w.ID]; held != nil {
			for _, n := range held.Services {
				if !slices.Contains(q.Services, n) {
					q.Services = append(q.Services, n)
				}
			}
		}
	}
	if len(q.Services) == 0 && !q.Exclusive {
		e.mu.Unlock()
		return nil, errors.New("select start tools or reserve named services first")
	}
	if r.Async {
		defer e.mu.Unlock()
		return e.submit(q, starts)
	}
	s, err := e.reserve(ctx, q)
	if err != nil {
		e.mu.Unlock()
		return nil, err
	}
	e.mu.Unlock()
	defer func() { e.finish(s, err != nil) }()
	output, err := e.execute(ctx, w, s, q, starts)
	return map[string]any{"workspace": w.ID, "services": slices.Clone(s.Services), "output": output}, err
}

func (e *Engine) execute(ctx context.Context, w Workspace, s *Stack, q *Ticket, starts []string) (string, error) {
	t, custom := e.c.Tools[q.Action]
	var output string
	var err error
	for _, name := range starts {
		e.mu.Lock()
		q.Starting = e.c.Tools[name].Repository
		e.save()
		e.mu.Unlock()
		if output, err = e.startTool(ctx, w, s, name); err != nil {
			return output, fmt.Errorf("%s: %w", name, err)
		}
	}
	if len(starts) > 0 {
		e.mu.Lock()
		q.Starting = ""
		if op := e.state.Operations[q.OperationID]; op != nil {
			op.Status = "running"
		}
		e.save()
		e.mu.Unlock()
	}
	if custom && t.Action != "start" {
		if t.Action == "test" && t.Repository != "" && s.Started[t.Repository] == "" {
			err = fmt.Errorf("choose a start tool for %s first", t.Repository)
			return "", err
		}
		output, err = e.run(ctx, w, t)
	}
	return output, err
}
