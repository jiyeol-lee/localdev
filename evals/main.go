package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
)

var root string
var providerData = os.Getenv("XDG_DATA_HOME")

func seedID() string { return "seed" + strings.ToLower(strings.TrimPrefix(filepath.Base(root), "ld.")) }

type job struct {
	Name, Harness     string
	Started, Finished time.Time
	Scenario          string
	prompt            string
	Failure           string
	Initial           string
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "relay" {
		if err := relay(os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	exe, err := os.Executable()
	must(err)
	root = filepath.Dir(exe)
	if len(os.Args) == 3 && os.Args[1] == "probe" {
		serveProbe(os.Args[2])
		return
	}
	if len(os.Args) == 2 {
		switch os.Args[1] {
		case "integration", "migrate":
			requireLocalDocker()
			stack(os.Getenv("LOCALDEV_WORKSPACE_ID")).integration(os.Getenv("LOCALDEV_REPO_DIR"))
			return
		case "directory":
			fmt.Println(directory())
			return
		}
	}
	suite := flag.String("suite", "baseline", "baseline, iterative, harnesses, coordination or install")
	smoke := flag.Bool("smoke", false, "exercise the real stack via MCP without launching model sessions")
	seed := flag.Int64("seed", time.Now().UnixNano(), "harness shuffle seed")
	providers := flag.String("harnesses", "codex,claude,agy,opencode", "comma-separated CLI pool")
	flag.Parse()
	fmt.Printf("Run directory %s\nSeed %d\n", root, *seed)
	if err := evaluate(*seed, *providers, *smoke, *suite); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

type scenario struct{ task, file string }

func requireLocalDocker() {
	require(strings.HasPrefix(os.Getenv("DOCKER_HOST"), "unix://"), "use a local Docker socket")
}

var suites = map[string][]scenario{
	"harnesses": {{"archive", "004-customer-archiving"}, {"budgets", "005-budget-import-validation"}, {"search", "006-directory-search-and-refresh"}, {"research", "003-research-customer-imports"}},
	"baseline":  {{"feature", "002-feature-customer-phone"}, {"bugfix", "001-bug-fix-duplicate-emails"}, {"research", "003-research-customer-imports"}},
	"iterative": {{"archive", "004-customer-archiving"}, {"budgets", "005-budget-import-validation"}, {"search", "006-directory-search-and-refresh"}},
}

func evaluate(seed int64, providers string, smoke bool, suite string) (err error) {
	var operations map[string]string
	var coordination coordinationReport
	defer func() {
		if problem := recover(); problem != nil {
			err = fmt.Errorf("run failed: %v", problem)
		}
		if smoke || suite == "install" || suite == "coordination" {
			report := map[string]any{"suite": suite, "passed": err == nil}
			if suite == "coordination" {
				report["coordination"] = coordination
				report["trace"] = "coordination.mcp"
			} else if smoke {
				report["suite"] = "smoke"
				report["trace"] = "smoke.mcp"
				report["operations"] = operations
			}
			if err != nil {
				report["error"] = err.Error()
			}
			jsonFile("report.json", report)
		}
	}()
	if suite == "coordination" {
		require(!smoke, "choose --smoke or --suite coordination")
		coordination.run()
		return nil
	}
	if suite == "install" {
		require(!smoke, "choose --smoke or --suite install")
		verifyInstall()
		return nil
	}
	require(len(suites[suite]) > 0, "unknown suite: "+suite)
	requireLocalDocker()
	if suite != "baseline" {
		require(!smoke, "use --smoke without a live suite")
		browser := os.Getenv("LOCALDEV_CHROMIUM")
		if browser == "" {
			for _, candidate := range []string{"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome", "chromium", "google-chrome"} {
				if bin, err := exec.LookPath(candidate); err == nil {
					browser = bin
					break
				}
			}
		}
		if _, err := os.Stat(browser); err != nil {
			return fmt.Errorf("set LOCALDEV_CHROMIUM to a Chromium executable for the iterative suite")
		}
		must(os.Setenv("LOCALDEV_CHROMIUM", browser))
	}
	home, err := os.UserHomeDir()
	must(err)
	base := os.Getenv("XDG_DATA_HOME")
	if base == "" {
		base = filepath.Join(home, ".local", "share")
	}
	dir := filepath.Join(base, "agentic-coding-tool", "localdev-evals")
	must(os.MkdirAll(dir, 0700))
	lock, err := os.OpenFile(filepath.Join(dir, "run.lock"), os.O_CREATE|os.O_RDWR, 0600)
	must(err)
	defer func() { must(lock.Close()) }()
	require(syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) == nil, "another independent evaluation is using this fixture")
	deps := filepath.Join(dir, "notifications")
	require(read(filepath.Join(deps, "bun.lock")) == read("evals/services/notification-service/bun.lock"), "run ./evals/cache to prepare dependencies")
	must(os.Symlink(filepath.Join(deps, "node_modules"), path("node_modules")))
	if os.Getenv("LOCALDEV_CHROMIUM") != "" {
		must(os.Mkdir(path("browser"), 0700))
		must(os.Symlink(filepath.Join(dir, "browser", "node_modules"), path("browser", "node_modules")))
		write(path("browser", "check.mjs"), read("evals/infra/browser/check.mjs"))
		if suite != "baseline" {
			write(path("browser", "search.mjs"), read("evals/infra/browser/search.mjs"))
		}
	}
	write(path("notification-check.mjs"), read("evals/notification-check.mjs"))
	must(os.Setenv("XDG_DATA_HOME", path("data")))
	must(os.MkdirAll(path("data", "localdev", "workspaces"), 0700))
	var jobs []*job
	if !smoke {
		pool := []string{}
		for _, name := range strings.Split(providers, ",") {
			require(name == "claude" || name == "codex" || name == "agy" || name == "opencode", "unknown CLI "+name)
			if _, err := exec.LookPath(name); err != nil {
				fmt.Println("unavailable", name)
				continue
			}
			status := map[string][]string{"codex": {"login", "status"}, "claude": {"auth", "status"}, "agy": {"models"}, "opencode": {"auth", "list"}}
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			probe := exec.CommandContext(ctx, name, status[name]...)
			err := probe.Run()
			cancel()
			if err != nil {
				fmt.Println("unavailable", name, err)
				continue
			}
			pool = append(pool, name)
		}
		require(len(pool) > 0, "no installed CLI in selected pool")
		if suite == "harnesses" {
			for _, name := range []string{"codex", "claude", "agy", "opencode"} {
				require(slices.Contains(pool, name) && len(pool) == 4, "harnesses requires all four signed-in CLIs")
			}
		}
		rng := rand.New(rand.NewSource(seed))
		for i, item := range suites[suite] {
			if i%len(pool) == 0 {
				rng.Shuffle(len(pool), func(i, j int) { pool[i], pool[j] = pool[j], pool[i] })
			}
			scenario := item.file
			text := strings.TrimSpace(read("evals/scenarios/" + scenario + ".md"))
			first, _, _ := strings.Cut(text, "\n## Follow-up")
			j := &job{Name: item.task, Harness: pool[i%len(pool)], Scenario: scenario, prompt: strings.TrimSpace(first)}
			jobs = append(jobs, j)
			fmt.Printf("%s → %s\n", scenario, j.Harness)
		}
	}
	for _, image := range []string{"postgres:15", "redis:7-alpine", "alpine:latest", "localdev-goaws:0.5.4", "oven/bun:1.3.5-alpine"} {
		docker("image", "inspect", "--format", "{{.Id}}", image)
	}
	baseline := setup()
	original := stack(seedID())
	defer cleanup(original)
	original.seed()
	fmt.Println("Seeded and stopped PostgreSQL and Redis.")
	controller := grader()
	defer controller.close()
	controller.status()
	installAudit()
	if smoke {
		operations = smokeRun(original)
		baseline()
		fmt.Println("PASS: eight repositories, selective startup, service calls and isolated volumes")
		return nil
	}
	for _, j := range jobs {
		j.prepare()
	}
	if suite != "baseline" {
		return iterative(jobs, original, baseline, seed, suite)
	}
	launchBatch(jobs)
	baseline()
	return inspect(jobs, original, seed)
}

func launchBatch(jobs []*job) {
	write(path("check-overlap"), "")
	stopEvents := observeDocker()
	var wg sync.WaitGroup
	for _, j := range jobs {
		wg.Add(1)
		go func() { defer wg.Done(); j.launch() }()
	}
	wg.Wait()
	stopEvents()
}

func (j *job) dir() string { return path("jobs", j.Name) }
func (j *job) prepare() {
	dir := j.dir()
	must(os.CopyFS(dir, os.DirFS("evals/services")))
	write(filepath.Join(dir, "AGENTS.md"), read("evals/workspace.md"))
	for _, name := range []string{"CLAUDE.md", "GEMINI.md"} {
		write(filepath.Join(dir, name), read(filepath.Join(dir, "AGENTS.md")))
	}
	env := fmt.Sprintf("export XDG_DATA_HOME='%s'\nunset LOCALDEV_THREAD\nexport LOCALDEV_RESTRICTED=1\nexport LOCALDEV_MCP_LOG='%s'\n", path("data"), path(j.Name+".mcp"))
	script := func(name, cmd string) {
		f := filepath.Join(dir, name)
		write(f, "#!/bin/sh\nset -eu\n"+env+"cd '"+root+"'\nexec "+cmd+"\n")
		must(os.Chmod(f, 0700))
	}
	write(filepath.Join(dir, "dev"), "#!/bin/sh\nexec '"+path("evaluate")+"' relay \"$@\"\n")
	must(os.Chmod(filepath.Join(dir, "dev"), 0700))
	script("mcp", "./localdev mcp --config "+path("config.json"))
	j.Initial = fingerprint(dir)
}

func (j *job) launch() {
	done, stopped := make(chan struct{}), make(chan struct{})
	go j.serve(done, stopped)
	defer func() { close(done); <-stopped }()
	j.Started = time.Now().UTC()
	defer func() {
		j.Finished = time.Now().UTC()
		if p := recover(); p != nil {
			j.Failure = fmt.Sprint(p)
		}
		fmt.Println(j.Name, "finished", j.Failure)
	}()
	prompt := j.prompt
	extra := path("data", "localdev", "workspaces")
	server := filepath.Join(j.dir(), "mcp")
	var args []string
	switch j.Harness {
	case "codex":
		args = []string{"exec", "--ephemeral", "--ignore-user-config", "--skip-git-repo-check", "--sandbox", "workspace-write", "--add-dir", extra, "--json", prompt}
	case "claude":
		args = []string{"--strict-mcp-config", "--mcp-config", fmt.Sprintf(`{"mcpServers":{"localdev":{"command":%q}}}`, server), "--permission-mode", "acceptEdits", "--allowedTools", "mcp__localdev__*", "Read", "Write", "Edit", "Glob", "Grep", "--add-dir", extra, "--output-format", "stream-json", "--verbose", "-p", prompt}
	case "opencode":
		args = []string{"run", "--standalone", "--format", "json", "--auto", prompt}
	case "agy":
		args = []string{"--no-server", "--mode", "auto", "--add-dir", extra, "--output-format", "stream-json", "-p", prompt}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Minute)
	defer cancel()
	c := exec.CommandContext(ctx, j.Harness, args...)
	c.Dir = j.dir()
	if j.Harness == "opencode" {
		c.Env = append(os.Environ(), "XDG_DATA_HOME="+providerData)
	}
	file, err := os.OpenFile(path(j.Name+".log"), os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
	must(err)
	c.Stdout = file
	c.Stderr = file
	err = c.Run()
	must(file.Close())
	must(err)
}

func jsonFile(name string, data any) {
	b, err := json.MarshalIndent(data, "", "  ")
	must(err)
	write(path(name), string(b)+"\n")
}
