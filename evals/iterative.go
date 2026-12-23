package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

type attempt struct {
	Job       job
	Round     int
	Revised   bool
	Workspace string
	Edits     map[string]string
	Changes   map[string]string
	Checks    []string
	Problems  []string
}

func (a *attempt) check(ok bool, message string) {
	if !ok {
		a.Problems = append(a.Problems, message)
	}
}

func iterative(jobs []*job, original stack, baseline func(), seed int64, suite string) (err error) {
	var attempts []*attempt
	var integrations []*event
	var problems []string
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("iterative evaluation: %v", p)
		}
		if err != nil {
			problems = append(problems, err.Error())
		}
		jsonFile("report.json", map[string]any{"seed": fmt.Sprint(seed), "suite": suite, "attempts": attempts, "integrations": integrations, "problems": problems, "passed": err == nil})
	}()
	rounds := 2
	if suite == "harnesses" {
		rounds = 1
	}
	for round := 1; round <= rounds; round++ {
		fmt.Println("Round", round)
		after, parseErr := strconv.Atoi(db("SELECT coalesce(max(seq),0) FROM trace"))
		must(parseErr)
		launchBatch(jobs)
		baseline()
		firstExit, lastStart := jobs[0].Finished, jobs[0].Started
		for _, j := range jobs {
			if j.Finished.Before(firstExit) {
				firstExit = j.Finished
			}
			if j.Started.After(lastStart) {
				lastStart = j.Started
			}
		}
		if !lastStart.Before(firstExit) {
			problems = append(problems, fmt.Sprintf("round %d: CLI processes did not overlap", round))
		}
		events, final := history(after)
		integrations = append(integrations, events...)
		issues := checkDocker(events, final)
		problems = append(problems, issues...)
		prefix := fmt.Sprintf("round-%d", round)
		must(os.Mkdir(path(prefix), 0700))
		must(os.Rename(path("lifecycle.jsonl"), path(prefix, "lifecycle.jsonl")))
		if len(final.Queue) > 0 {
			return fmt.Errorf("round %d: agents left queued work", round)
		}
		for ws, held := range final.Sessions {
			if held.Active != nil {
				return fmt.Errorf("round %d: active operation left by %s", round, ws)
			}
			problems = append(problems, fmt.Sprintf("round %d: %s did not release services", round, final.Workspaces[ws].Thread))
			releaseSession(ws)
		}
		for _, w := range final.Workspaces {
			require(w.Thread != "", "workspace without an observed creation or attachment")
		}
		require(len(final.Workspaces) <= 3, "unexpected extra workspace")
		for _, j := range jobs {
			answer, stops := transcript(j)
			write(path(prefix, j.Name+".answer"), answer)
			a := &attempt{Job: *j, Round: round, Changes: map[string]string{}}
			attempts = append(attempts, a)
			a.check(j.Failure == "", "harness failure: "+j.Failure)
			a.check(len(stops) == 0, "attempted direct shutdown: "+strings.Join(stops, ", "))
			a.check(j.Initial == fingerprint(j.dir()), "edited the reference copy")
			for id, w := range final.Workspaces {
				if w.Thread == j.Name {
					a.Workspace = id
					a.Edits = w.Edits
				}
			}
			if j.Name == "research" {
				a.check(a.Workspace == "" && verifyReadOnly(j, answer), "research changed files, created workspace or missed analysis")
				must(os.Rename(path(j.Name+".log"), path(prefix, j.Name+".log")))
				if _, err := os.Stat(path(j.Name + ".mcp")); err == nil {
					must(os.Rename(path(j.Name+".mcp"), path(prefix, j.Name+".mcp")))
				}
				continue
			}
			a.check(a.Workspace != "", "no workspace")
			if round == 2 {
				for _, first := range attempts[:len(jobs)] {
					if first.Job.Name != j.Name {
						continue
					}
					a.check(a.Workspace == first.Workspace, "workspace changed between rounds")
					for repo, dir := range first.Edits {
						a.check(a.Edits[repo] == dir, "lost checkout: "+repo)
					}
				}
			}
			a.auditCalls(events)
			for _, ext := range []string{".log", ".mcp"} {
				if err := os.Rename(path(j.Name+ext), path(prefix, j.Name+ext)); err != nil && !os.IsNotExist(err) {
					must(err)
				}
			}
			a.verify()
			fmt.Printf("Round %d %s checks %v, problems %v\n", round, j.Name, a.Checks, a.Problems)
			if round < rounds {
				_, follow, found := strings.Cut(read("evals/scenarios/"+j.Scenario+".md"), "\n## Follow-up")
				require(found, "missing follow-up")
				j.prompt = fmt.Sprintf("Continue the same task in the existing localdev workspace %s. Reuse the edited checkout paths %v.\n\nOriginal request\n%s\n\nPrevious progress\n%s\n\nFollow-up\n%s", a.Workspace, a.Edits, j.prompt, answer, strings.TrimSpace(follow))
				j.Failure = ""
			}
		}
		baseline()
		original.checkMain()
	}
	contested := false
	for _, ev := range integrations {
		if ev.Contended {
			contested = true
		}
	}
	if !contested {
		problems = append(problems, "inconclusive: no verified asynchronous handoff during an active integration")
	}
	for _, a := range attempts {
		if len(a.Problems) > 0 {
			problems = append(problems, fmt.Sprintf("round %d %s: %s", a.Round, a.Job.Name, strings.Join(a.Problems, ", ")))
		}
	}
	if len(problems) > 0 {
		return fmt.Errorf("suite incomplete, see report.json")
	}
	fmt.Println("PASS: concurrent tasks and independent application checks", suite)
	return nil
}

func (a *attempt) auditCalls(events []*event) {
	b, err := os.ReadFile(path(a.Job.Name + ".mcp"))
	if err != nil {
		a.check(false, "missing MCP trace")
		return
	}
	want := "integration"
	if a.Job.Name == "search" {
		want = "web_test"
	}
	verified := false
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		if line == "" {
			continue
		}
		var c struct {
			Tool, Phase, Workspace string
			Failed                 bool
		}
		must(json.Unmarshal([]byte(line), &c))
		a.check(c.Workspace == "" || c.Workspace == a.Workspace, "foreign workspace request")
		if c.Phase == "end" && c.Tool == want {
			verified = !c.Failed && c.Workspace == a.Workspace
		}
	}
	a.check(verified, "missing successful MCP "+want)
	if want == "integration" {
		ok := false
		for _, ev := range events {
			if ev.Workspace == a.Workspace {
				ok = ev.Passed && ev.Submitted && ev.ResultRead
			}
		}
		a.check(ok, "missing successful asynchronous integration and matching operation_status result")
	}
	if a.Job.Name == "budgets" {
		ranWorker := false
		for _, e := range events {
			if e.Workspace == a.Workspace && e.Passed && e.Services["dataproc"] != "" {
				ranWorker = true
			}
		}
		a.check(ranWorker, "no successful integration with the data worker running")
	}
}

func releaseSession(workspace string) {
	c := grader()
	defer c.close()
	c.attach(workspace)
	c.call("session_release")
}

func (a *attempt) verify() {
	defer func() {
		if p := recover(); p != nil {
			a.check(false, fmt.Sprint(p))
		}
	}()
	repos := map[string][]string{"archive": {"api"}, "budgets": {"api", "dataproc"}, "search": {"web"}}[a.Job.Name]
	var starts []string
	for _, repo := range repos {
		dir := a.Edits[repo]
		require(dir != "", "missing worktree for "+repo)
		changed := command(dir, nil, "", "git", "status", "--porcelain", "--untracked-files=all")
		a.Changes[repo] = changed
		a.check(changed != "", "no changes in "+repo)
		if repo != "web" {
			a.check(strings.Contains(changed, "_test.go"), "missing Go regression tests in "+repo)
		} else {
			a.check(len(a.Edits) == 1, "frontend task edited a backend")
		}
		if repo == "web" {
			starts = append(starts, "web_start_staging")
		} else {
			starts = append(starts, repo+"_start")
		}
	}
	snapshot := a.snapshot()
	if a.Round == 2 {
		a.Revised = read(path("round-1", a.Job.Name+".snapshot")) != snapshot
		a.check(a.Revised, "follow-up did not change the checkout")
	}
	write(path(fmt.Sprintf("round-%d", a.Round), a.Job.Name+".snapshot"), snapshot)
	c := grader()
	defer c.close()
	c.attach(a.Workspace)
	for _, repo := range repos {
		if repo != "web" {
			a.verifyUnitTests(c, repo)
		}
	}
	// Rebuild only after all agent traces have closed. Grader calls never earn agent credit.
	defer func() {
		if _, ok := c.status().Sessions[a.Workspace]; ok {
			c.call("session_release")
		}
	}()
	c.invoke("session_acquire", map[string]any{"services": repos})
	for _, start := range starts {
		c.call(start)
	}
	s := stack(a.Workspace)
	if a.Job.Name == "search" {
		a.Checks = append(a.Checks, run("bun", "--no-install", path("browser", "search.mjs"), strconv.Itoa(a.Round)))
		return
	}
	s.validateSeed()
	if a.Round == 1 {
		s.reports("CREATE TABLE workspace_marker AS SELECT '" + a.Workspace + "'::text AS owner;")
	} else {
		require(s.reports("SELECT owner FROM workspace_marker;") == a.Workspace, "reports data lost across rounds")
		a.Checks = append(a.Checks, "retained reports data")
	}
	switch a.Job.Name {
	case "archive":
		a.archive(s)
	case "budgets":
		a.budgets(s)
	}
}

// Keep checking the running application even when a submitted test fails.
func (a *attempt) verifyUnitTests(c *evalClient, repo string) {
	defer func() {
		if p := recover(); p != nil {
			a.check(false, fmt.Sprintf("%s unit tests: %v", repo, p))
		}
	}()
	output := c.call(repo + "_unit_test")
	require(strings.Contains(output, "--- PASS: Test"), repo+" has no passing Go tests")
	a.Checks = append(a.Checks, repo+" unit tests passed")
}

func (a *attempt) snapshot() string {
	var out strings.Builder
	for _, repo := range []string{"api", "dataproc", "web"} {
		dir := a.Edits[repo]
		if dir == "" {
			continue
		}
		for _, file := range strings.Split(command(dir, nil, "", "git", "ls-files", "--cached", "--others", "--exclude-standard"), "\n") {
			if file == "" {
				continue
			}
			data, err := os.ReadFile(filepath.Join(dir, file))
			if os.IsNotExist(err) {
				continue
			}
			must(err)
			fmt.Fprintf(&out, "%s/%s\n%s\n", repo, file, data)
		}
	}
	return out.String()
}
