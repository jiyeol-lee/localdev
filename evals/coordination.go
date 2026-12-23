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

type coordinationReport struct {
	Checks     []string
	Workspaces map[string]string
	Operations map[string]string
	Blockers   [][]string
	Handoff    map[string][]string
}

func (r *coordinationReport) passed(check string) {
	fmt.Println("PASS:", check)
	r.Checks = append(r.Checks, check)
}

func workspaceDir(c *evalClient) string {
	return path("data", "localdev", "workspaces", c.workspace)
}

func (r *coordinationReport) task(c *evalClient, name string, edits ...string) {
	c.connect(path("coordination.mcp"))
	c.create(name)
	r.Workspaces[name] = c.workspace
	for _, repo := range edits {
		c.invoke("worktree_create", map[string]any{"repository": repo})
		dir := c.status().Workspaces[c.workspace].Edits[repo]
		require(dir == filepath.Join(workspaceDir(c), "repos", repo), "wrong checkout for "+name+"/"+repo)
		require(command(dir, nil, "", "git", "branch", "--show-current") == "localdev/"+c.workspace, "wrong branch for "+repo)
		settings := filepath.Join(dir, settingsPath[repo])
		require(read(settings) == fixture(repo, "environment"), "setup hook failed for "+repo)
		write(settings, name+"/"+repo)
	}
}

func submitTest(c *evalClient, tool string, repos ...string) operationResult {
	var starts []string
	for _, repo := range repos {
		starts = append(starts, repo+"_start")
	}
	return operation(c.invoke(tool, map[string]any{"async": true, "start": starts}))
}

func await(c *evalClient, id, want string) operationResult {
	until := time.Now().Add(20 * time.Second)
	for {
		op := operation(c.invoke("operation_status", map[string]any{"operationId": id}))
		require(op.ID == id && op.Workspace == c.workspace, "operation identity changed")
		if op.Status == want {
			return op
		}
		require(time.Now().Before(until) && slices.Contains([]string{"queued", "starting", "running"}, op.Status),
			fmt.Sprintf("%s expected %s, got %s: %s", id, want, op.Status, op.Error))
		time.Sleep(40 * time.Millisecond)
	}
}

func (r *coordinationReport) checkWaiting(c *evalClient, id string, owners ...string) {
	op := operation(c.invoke("queue_status", map[string]any{"operationId": id}))
	slices.Sort(op.BlockedBy)
	slices.Sort(owners)
	r.Blockers = append(r.Blockers, op.BlockedBy)
	require(op.ID == id && op.Workspace == c.workspace && op.Status == "queued" && op.Position == 1 && slices.Equal(op.BlockedBy, owners),
		fmt.Sprintf("expected blockers %v for %s, got %+v", owners, id, op))
	_, held := c.status().Sessions[c.workspace]
	require(!held, "blocked request acquired a partial reservation")
	started, err := filepath.Glob(path(c.workspace + "-*.started"))
	must(err)
	require(len(started) == 0, fmt.Sprintf("services started before grant: %v", started))
}

func stopCoordinationDaemon(c *evalClient) {
	c.call("daemon_stop")
	until := time.Now().Add(5 * time.Second)
	for {
		_, err := os.Stat(path("data", "localdev", "daemon.sock"))
		if os.IsNotExist(err) {
			return
		}
		must(err)
		require(time.Now().Before(until), "daemon socket survived shutdown")
		time.Sleep(20 * time.Millisecond)
	}
}

func (r *coordinationReport) stopAfterFailure() {
	defer func() {
		if problem := recover(); problem != nil {
			fmt.Fprintln(os.Stderr, "Coordination cleanup failed:", problem)
		}
	}()
	if _, err := os.Stat(path("data", "localdev", "daemon.sock")); os.IsNotExist(err) {
		return
	}
	c := grader()
	defer c.close()
	for _, id := range r.Workspaces {
		c.attach(id)
	}
	if id := r.Workspaces["directory"]; id != "" {
		_ = os.WriteFile(path("data", "localdev", "workspaces", id, "finish"), nil, 0600)
	}
	for until := time.Now().Add(10 * time.Second); time.Now().Before(until); {
		live := c.status()
		if len(live.Sessions) == 0 && len(live.Queue) == 0 {
			stopCoordinationDaemon(c)
			return
		}
		for _, q := range live.Queue {
			callMCP(c.session, "queue_cancel", map[string]any{"operationId": q.OperationID})
		}
		for id, s := range live.Sessions {
			if s.Active == nil {
				callMCP(c.session, "session_release", map[string]any{"workspace": id})
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	fmt.Fprintln(os.Stderr, "Could not drain the isolated coordination run:", root)
}

func (r *coordinationReport) checkHandoff(live state) {
	want := map[string][]string{
		"directory": {"web"},
		"delivery":  {"events"},
		"forecast":  {"algo", "api", "dataproc", "notifications", "planning"},
		"summary":   {"ai"},
	}
	require(len(live.Sessions) == len(want) && len(live.Queue) == 0, "unexpected session or queue count after handoff")
	r.Handoff = map[string][]string{}
	for name, repos := range want {
		s := live.Sessions[r.Workspaces[name]]
		slices.Sort(s.Services)
		r.Handoff[name] = s.Services
		require(s.Owner == r.Workspaces[name] && slices.Equal(s.Services, repos),
			fmt.Sprintf("%s should hold %v, got %+v", name, repos, s))
		for _, repo := range repos {
			require(s.Started[repo] == repo+"_start", "missing start for "+repo)
		}
	}
}

func (r *coordinationReport) run() {
	checkMain := setup()
	probeConfig()
	r.Workspaces = map[string]string{}
	r.Operations = map[string]string{}
	defer func() {
		if problem := recover(); problem != nil {
			r.stopAfterFailure()
			panic(problem)
		}
	}()
	directory, delivery := new(evalClient), new(evalClient)
	forecast, summary := new(evalClient), new(evalClient)
	defer directory.close()
	defer delivery.close()
	defer forecast.close()
	defer summary.close()
	r.task(directory, "directory", "web", "api")
	r.task(delivery, "delivery", "events", "notifications")
	r.task(forecast, "forecast", "api", "dataproc", "algo")
	r.task(summary, "summary", "ai")
	r.passed("independent worktrees, branches and setup hooks")

	held := submitTest(directory, "hold", "web", "api")
	r.Operations["directory"] = held.ID
	await(directory, held.ID, "running")
	web := inspectProbe(directory, "web", "directory/web")
	api := inspectProbe(directory, "api", "directory/api")
	send := submitTest(delivery, "verify", "events", "notifications")
	r.Operations["delivery"] = send.ID
	await(delivery, send.ID, "succeeded")
	events := inspectProbe(delivery, "events", "delivery/events")
	inspectProbe(delivery, "notifications", "delivery/notifications")
	r.passed("two independent stacks run concurrently")

	waiting := submitTest(forecast, "verify", "api", "dataproc", "algo", "planning", "notifications")
	r.Operations["forecast"] = waiting.ID
	r.checkWaiting(forecast, waiting.ID, directory.workspace, delivery.workspace)
	directory.reject("queue_cancel", map[string]any{"operationId": waiting.ID})
	var local struct{ Data string }
	must(json.Unmarshal([]byte(forecast.call("inspect_api")), &local))
	require(local.Data == "forecast/api", "queued command read another checkout")
	forecast.close()
	forecast.connect(path("coordination.mcp"))
	forecast.attach(r.Workspaces["forecast"])
	r.checkWaiting(forecast, waiting.ID, directory.workspace, delivery.workspace)
	r.passed("five-service request waits atomically across disconnect and preserves local edits")

	later := submitTest(summary, "verify", "planning")
	r.Operations["cancelled"] = later.ID
	delivery.call("notifications_stop")
	r.checkWaiting(forecast, waiting.ID, directory.workspace)
	continued := operation(delivery.call("events_start", `{"async":true}`))
	r.Operations["events"] = continued.ID
	await(delivery, continued.ID, "succeeded")
	require(inspectProbe(delivery, "events", "delivery/events") == events, "partial release replaced events")
	queued := operation(summary.invoke("queue_status", map[string]any{"operationId": later.ID}))
	require(queued.Status == "queued" && queued.Position == 2, "later request skipped a conflicting waiter")
	await(directory, held.ID, "running")
	summary.invoke("queue_cancel", map[string]any{"operationId": later.ID})
	await(summary, later.ID, "cancelled")
	independent := submitTest(summary, "verify", "ai")
	r.Operations["summary"] = independent.ID
	await(summary, independent.ID, "succeeded")
	ai := inspectProbe(summary, "ai", "summary/ai")
	r.passed("conflicting request cancels while unrelated work passes the queue")

	write(filepath.Join(workspaceDir(directory), "finish"), "")
	failure := await(directory, held.ID, "failed")
	line, _, _ := strings.Cut(failure.Output, "\n")
	require(line == "controlled-failure", "unexpected test failure: "+failure.Error)
	retry := submitTest(directory, "verify", "api", "web")
	r.Operations["retry"] = retry.ID
	await(directory, retry.ID, "succeeded")
	require(inspectProbe(directory, "api", "directory/api") == api, "retry replaced the API")
	r.checkWaiting(forecast, waiting.ID, directory.workspace)
	r.passed("one blocker releases, the other retries without restarting services")

	directory.call("api_stop")
	result := await(forecast, waiting.ID, "succeeded")
	require(result.Output == forecast.workspace, "wrong forecast result")
	r.checkHandoff(forecast.status())
	for _, repo := range []string{"api", "dataproc", "algo"} {
		inspectProbe(forecast, repo, "forecast/"+repo)
	}
	inspectProbe(forecast, "planning", "")
	inspectProbe(forecast, "notifications", "")
	require(inspectProbe(directory, "web", "directory/web") == web, "handoff replaced web")
	require(inspectProbe(delivery, "events", "delivery/events") == events, "handoff replaced events")
	require(inspectProbe(summary, "ai", "summary/ai") == ai, "handoff replaced summary")
	r.passed("handoff uses edited and clean checkouts without interrupting three unrelated services")

	for _, c := range []*evalClient{forecast, directory, delivery, summary} {
		c.call("session_release")
		require(read(filepath.Join(workspaceDir(c), "runs")) == c.workspace+"\n", "missing or repeated execution for "+c.workspace)
	}
	live := directory.status()
	require(len(live.Queue) == 0 && len(live.Sessions) == 0 && live.Problem == "", "scheduler did not drain")
	for key := range spec.Repositories {
		_, err := os.Stat(path(key + ".sock"))
		require(os.IsNotExist(err), "listener survived release: "+key)
	}
	checkMain()
	r.passed("each verification ran once, all services stopped and main stayed clean")
	stopCoordinationDaemon(directory)
	forecast.close()
	forecast.connect(path("coordination.mcp"))
	forecast.attach(r.Workspaces["forecast"])
	recovered := operation(forecast.invoke("operation_status", map[string]any{"operationId": waiting.ID}))
	require(recovered.ID == waiting.ID && recovered.Status == "succeeded" && recovered.Output == result.Output, "lost result across daemon restart")
	require(read(filepath.Join(workspaceDir(forecast), "runs")) == forecast.workspace+"\n", "daemon replayed the completed test")
	stopCoordinationDaemon(forecast)
	r.passed("completed result survives daemon restart")
}
