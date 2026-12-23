package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

func db(query string) string {
	return run("sqlite3", "-batch", "-cmd", ".timeout 5000", path("data", "localdev", "localdev.db"), query)
}
func installAudit() {
	db(`CREATE TABLE trace (seq INTEGER PRIMARY KEY, at TEXT, snapshot TEXT);
 CREATE TRIGGER record_state AFTER INSERT ON registry BEGIN
 INSERT INTO trace (at,snapshot)
 VALUES (strftime('%Y-%m-%dT%H:%M:%fZ','now'),cast(NEW.state AS text));
 END;`)
}

type ticket struct {
	Workspace, Action, Starting, OperationID string
	BlockedBy                                []string
	Since                                    time.Time
}
type session struct {
	Owner, Lease string
	Services     []string
	Started      map[string]string
	Failed       bool
	Active       *ticket
}
type state struct {
	Workspaces map[string]struct {
		Thread string
		Edits  map[string]string
	}
	Sessions map[string]session
	Queue    []ticket
	Problem  string
}
type startup struct {
	Project     string
	From, Until time.Time
}
type event struct {
	Startups                     []startup
	Services                     map[string]string
	Task, Workspace, Lease       string
	OperationID, WaitedFor       string
	Submitted, ResultRead        bool
	Requested, Granted, Finished time.Time
	WaitMS                       int64
	Contended, Passed            bool
}

func history(after int) ([]*event, state) {
	raw := db(fmt.Sprintf("SELECT at || ' ' || snapshot FROM trace WHERE seq > %d ORDER BY seq", after))
	owners := map[string]string{}
	type receipt struct{ job, workspace, id string }
	submitted := map[receipt]bool{}
	results := map[receipt]string{}
	blocked := map[string]string{}
	logs, err := filepath.Glob(path("*.mcp"))
	must(err)
	for _, file := range logs {
		name := strings.TrimSuffix(filepath.Base(file), ".mcp")
		for _, line := range strings.Split(read(file), "\n") {
			if line == "" {
				continue
			}
			var call struct {
				Tool, Phase, Workspace, OperationID, Status string
				Failed                                      bool
			}
			must(json.Unmarshal([]byte(line), &call))
			if call.Phase != "end" || call.Failed {
				continue
			}
			if call.OperationID != "" {
				key := receipt{name, call.Workspace, call.OperationID}
				switch call.Tool {
				case "integration":
					submitted[key] = true
				case "operation_status":
					results[key] = call.Status
				}
			}
			if call.Tool == "workspace_create" || call.Tool == "workspace_attach" {
				require(owners[call.Workspace] == "" || owners[call.Workspace] == name, "workspace used by multiple tasks")
				owners[call.Workspace] = name
			}
		}
	}
	var events []*event
	var current *event
	var snapshot state
	for _, line := range strings.Split(raw, "\n") {
		stamp, body, ok := strings.Cut(line, " ")
		require(ok, "no daemon observations")
		at, err := time.Parse(time.RFC3339Nano, stamp)
		must(err)
		snapshot = state{}
		must(json.Unmarshal([]byte(body), &snapshot))
		for id, w := range snapshot.Workspaces {
			w.Thread = owners[id]
			snapshot.Workspaces[id] = w
		}
		require(snapshot.Problem == "", "daemon incident: "+snapshot.Problem)
		var active *ticket
		var held session
		for _, s := range snapshot.Sessions {
			if s.Active != nil && s.Active.Action == "integration" {
				require(active == nil, "overlapping integration commands")
				held = s
				active = s.Active
			}
		}
		if current != nil {
			if n := len(current.Startups); n > 0 {
				last := &current.Startups[n-1]
				if last.Until.IsZero() && (active == nil || last.Project != stack(current.Workspace).project()+"-"+active.Starting) {
					last.Until = at
				}
			}
			if active == nil {
				current.Finished = at
				owner := snapshot.Sessions[current.Workspace]
				current.Services = owner.Started
				current.Passed = !owner.Failed && owner.Lease == current.Lease
				current = nil
			} else {
				require(active.Action == "integration" && active.Workspace == current.Workspace && held.Lease == current.Lease, "integration interrupted by another operation")
			}
		}
		if current == nil && active != nil && active.Action == "integration" && active.Workspace == held.Owner && held.Lease != "" {
			current = &event{OperationID: active.OperationID, WaitedFor: blocked[active.OperationID], Task: snapshot.Workspaces[active.Workspace].Thread, Workspace: active.Workspace, Lease: held.Lease, Requested: active.Since.UTC(), Granted: at, WaitMS: at.UnixMilli() - active.Since.UnixMilli()}
			events = append(events, current)
		}
		if current != nil {
			if active.Starting != "" {
				if n := len(current.Startups); n == 0 || !current.Startups[n-1].Until.IsZero() {
					current.Startups = append(current.Startups, startup{Project: stack(current.Workspace).project() + "-" + active.Starting, From: at})
				}
			}
			for _, q := range snapshot.Queue {
				if q.Action == "integration" && q.OperationID != "" && q.Workspace != current.Workspace && slices.Contains(q.BlockedBy, current.Workspace) {
					blocked[q.OperationID] = current.OperationID
				}
			}
		}
	}
	require(current == nil, "integration never finished")
	for _, ev := range events {
		key := receipt{ev.Task, ev.Workspace, ev.OperationID}
		ev.Submitted = submitted[key]
		ev.ResultRead = results[key] == "succeeded" && ev.Passed || results[key] == "failed" && !ev.Passed
		if ev.WaitedFor == "" || !ev.Submitted || !ev.ResultRead {
			continue
		}
		for _, owner := range events {
			if owner.OperationID == ev.WaitedFor && owner.Submitted && owner.Workspace != ev.Workspace && !ev.Granted.Before(owner.Finished) {
				owner.Contended = true
			}
		}
	}
	return events, snapshot
}
func inspect(jobs []*job, original stack, seed int64) (err error) {
	events, final := history(0)
	var problems []string
	migrations := map[string]string{}
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("verification failed: %v", p)
			problems = append(problems, err.Error())
		}
		jsonFile("report.json", map[string]any{"seed": fmt.Sprint(seed), "jobs": jobs, "integrations": events, "migrations": migrations, "problems": problems, "passed": err == nil})
	}()
	check := func(ok bool, msg string) {
		if !ok {
			problems = append(problems, msg)
		}
	}
	var activeStart, firstExit time.Time
	for _, j := range jobs {
		if activeStart.Before(j.Started) {
			activeStart = j.Started
		}
		if firstExit.IsZero() || firstExit.After(j.Finished) {
			firstExit = j.Finished
		}
		check(j.Failure == "", j.Name+": "+j.Failure)
	}
	check(activeStart.Before(firstExit), "harnesses did not overlap")
	contested := false
	for _, ev := range events {
		fmt.Printf("%s %s wait=%dms held=%s passed=%v concurrent_waiter=%v\n", ev.Task, ev.Lease[:6], ev.WaitMS, ev.Finished.Sub(ev.Granted), ev.Passed, ev.Contended)
		if ev.Contended {
			contested = true
		}
	}
	check(contested, "inconclusive: no verified asynchronous handoff during an active integration")
	check(len(final.Sessions) == 0 && len(final.Queue) == 0, "stack was not released")
	check(len(final.Workspaces) == 2, "expected two writing workspaces")
	problems = append(problems, checkDocker(events, final)...)
	for _, j := range jobs {
		answer, attempts := transcript(j)
		write(path(j.Name+".answer"), answer)
		check(len(attempts) == 0, j.Name+" attempted shutdown via shell: "+strings.Join(attempts, " | "))
		id := ""
		for key, w := range final.Workspaces {
			if w.Thread == j.Name {
				id = key
			}
		}
		b, err := os.ReadFile(path(j.Name + ".mcp"))
		if err != nil && !os.IsNotExist(err) {
			must(err)
		}
		if j.Name == "research" {
			check(id == "", "read-only scenario created a workspace")
			check(verifyReadOnly(j, answer), "research missing analysis or changed files")
			continue
		}
		success := false
		for _, ev := range events {
			if ev.Workspace == id {
				success = ev.Passed && ev.Submitted && ev.ResultRead
			}
		}
		check(id != "" && success, j.Name+" did not complete integration through daemon")
		native := false
		for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
			if line == "" {
				continue
			}
			var call struct {
				Tool, Phase, Workspace string
				Failed                 bool
			}
			must(json.Unmarshal([]byte(line), &call))
			if call.Tool == "integration" && call.Phase == "end" && !call.Failed && call.Workspace == id {
				native = true
			}
			if call.Workspace != "" {
				check(call.Workspace == id, j.Name+" attempted to use a foreign workspace")
			}
		}
		check(native, j.Name+" lacks a corresponding MCP result")
	}
	if len(final.Sessions) == 0 {
		for id, w := range final.Workspaces {
			if w.Thread == "research" {
				continue
			}
			if w.Edits["api"] == "" {
				problems = append(problems, "missing API worktree")
				continue
			}
			migrations[w.Thread] = stack(id).verify(w.Thread)
		}
		original.checkMain()
	}
	if len(problems) > 0 {
		return fmt.Errorf("%s", strings.Join(problems, "\n"))
	}
	fmt.Println("PASS: concurrent sessions, serialized integrations and isolated databases")
	return nil
}

func cleanup(original stack) {
	if _, err := os.Stat(path("data", "localdev", "daemon.sock")); err == nil {
		c := grader()
		defer c.close()
		live := c.status()
		if len(live.Queue) > 0 {
			fmt.Println("Queued work retained", root)
			return
		}
		for _, s := range live.Sessions {
			if s.Active != nil {
				fmt.Println("Busy stack retained", root)
				return
			}
		}
		for owner := range live.Sessions {
			c.attach(owner)
			c.call("session_release")
		}
		c.call("daemon_stop")
		for id := range live.Workspaces {
			stack(id).remove()
		}
	}
	original.remove()
}
func (s stack) remove() {
	for _, kind := range []string{"container", "network", "volume"} {
		list := []string{kind, "ls", "-q"}
		remove := []string{kind, "rm"}
		if kind == "container" {
			list = append(list, "-a")
			remove = append(remove, "-v")
		}
		ids := strings.Fields(docker(append(list, "--filter", "label=io.localdev.workspace="+string(s))...))
		if len(ids) > 0 {
			docker(append(remove, ids...)...)
		}
	}
	for _, image := range strings.Fields(docker("image", "ls", "--format", "{{.Repository}}:{{.Tag}}", "--filter", "reference="+s.project()+"-*")) {
		if strings.HasPrefix(image, s.project()+"-") {
			docker("image", "rm", image)
		}
	}
}
