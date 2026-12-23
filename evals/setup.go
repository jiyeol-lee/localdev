package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

type repository struct {
	Dir, Compose, AfterCreate string
	Tools                     map[string]json.RawMessage
	Volumes                   map[string]struct{ Strategy, Source string }
}

var settingsPath = map[string]string{
	"api":           "config/runtime.env",
	"dataproc":      "src/.env",
	"notifications": ".env",
	"algo":          "solver/local.env",
	"planning":      ".env",
	"events":        ".env",
	"ai":            "src/.env",
	"web":           "config/web.env",
}

var spec struct{ Repositories map[string]repository }

func configuredTool(name string) bool {
	for _, repo := range spec.Repositories {
		if _, ok := repo.Tools[name]; ok {
			return true
		}
	}
	return false
}

func fixture(repo, file string) string {
	return read(path("fixtures", spec.Repositories[repo].Dir, file))
}

func setup() func() {
	raw := strings.ReplaceAll(read("evals/config.json"), "SEED", seedID())
	must(json.Unmarshal([]byte(raw), &spec))
	write(path("config.json"), raw)
	must(os.CopyFS(path("fixtures"), os.DirFS("evals/fixtures")))
	initial := map[string]string{}
	for key, r := range spec.Repositories {
		dir := path("services", r.Dir)
		must(os.CopyFS(dir, os.DirFS(filepath.Join("evals", "services", r.Dir))))
		if key != "web" && key != "notifications" {
			must(os.CopyFS(filepath.Join(dir, "internal", "lab"), os.DirFS("evals/internal/lab")))
			write(filepath.Join(dir, "internal", "lab", "go.mod"), "module github.com/jiyeol-lee/localdev/evals/internal/lab\n\ngo 1.25\n")
			write(filepath.Join(dir, "go.mod"), "module github.com/jiyeol-lee/localdev/evals/services/"+r.Dir+"\n\ngo 1.25\n\nrequire github.com/jiyeol-lee/localdev/evals/internal/lab v0.0.0\nreplace github.com/jiyeol-lee/localdev/evals/internal/lab => ./internal/lab\n")
		}
		git := func(args ...string) string { return command(dir, nil, "", "git", args...) }
		git("init", "-q", "-b", "main")
		git("add", ".")
		git("-c", "user.name=Localdev", "-c", "user.email=local@localhost", "-c", "commit.gpgsign=false", "commit", "-qm", "Seed "+r.Dir)
		initial[key] = git("rev-parse", "HEAD")
		target := filepath.Join(dir, settingsPath[key])
		must(os.MkdirAll(filepath.Dir(target), 0700))
		env := fixture(key, "environment")
		write(target, env)
	}
	return func() {
		for key, r := range spec.Repositories {
			dir := path("services", r.Dir)
			git := func(args ...string) string { return command(dir, nil, "", "git", args...) }
			require(git("rev-parse", "HEAD") == initial[key] && git("status", "--porcelain") == "" && read(filepath.Join(dir, settingsPath[key])) == fixture(key, "environment"), "main changed: "+key)
		}
	}
}

func (s stack) checkMount(repo, key, target string) {
	mounts := docker("inspect", "--format", "{{range .Mounts}}{{println .Name}}{{end}}", s.container(target))
	name := s.volume(repo, key)
	require(slices.Contains(strings.Fields(mounts), name), fmt.Sprintf("%s mounted %q, expected %s", repo, mounts, name))
}
func (s stack) checkVolumes() {
	for repo, r := range spec.Repositories {
		if len(r.Volumes) == 0 {
			continue
		}
		for key, v := range r.Volumes {
			target := repo
			switch key {
			case "pg":
				target += "-postgres"
			case "reports":
				target = "reports-db"
			case "cache":
				target += "-redis"
			}
			s.checkMount(repo, key, target)
			name := s.volume(repo, key)
			if key == "records" {
				records := docker("run", "--pull=never", "--rm", "--network", "none", "--mount", "type=volume,source="+name+",target=/data,readonly", "alpine:latest", "cat", "/data/records")
				hasSeed := strings.Contains(records, strings.TrimSpace(fixture(repo, "records.txt")))
				require(hasSeed == (v.Strategy == "clone"), repo+" records violate "+v.Strategy)
				require(strings.Contains(records, "plan-16") || strings.Contains(records, "budget"), repo+" did not process a plan")
			}
		}
	}
}

const backendSelection = `{"async":true,"start":["api_start","dataproc_start","notifications_start","algo_start","planning_start","events_start","ai_start"]}`
const allSelection = `{"start":["web_start_local","api_start","dataproc_start","notifications_start","algo_start","planning_start","events_start","ai_start"]}`

func verifyNetworkBoundary(a, b stack) {
	name := a.container("notifications-redis")
	address := docker("inspect", "-f", "{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}", name)
	require(address != "", "Redis has no network address")
	ping := func(network string) (string, error) {
		cmd := exec.Command("docker", "run", "--rm", "--pull=never", "--network", network, "redis:7-alpine", "redis-cli", "-t", "2", "-h", address, "PING")
		out, err := cmd.CombinedOutput()
		return strings.TrimSpace(string(out)), err
	}
	own, err := ping(a.project())
	must(err)
	require(own == "PONG", "Redis not reachable on own network")
	other, err := ping(b.project())
	require(err != nil && strings.Contains(other, "Could not connect to Redis"), "expected a connection failure across networks, got: "+other)
	require(docker("inspect", "--format", "{{len .NetworkSettings.Networks}}", name) == "1", "Redis attached to another network")
	fmt.Println("Network isolation verified: Redis reachable from its own network and blocked from the peer.")
}

func smokeRun(original stack) map[string]string {
	var alpha, beta, gamma evalClient
	for _, c := range []*evalClient{&alpha, &beta, &gamma} {
		c.connect(path("smoke.mcp"))
		defer c.close()
	}
	alpha.verifyTools()
	alpha.create("Customer directory")
	beta.create("Customer directory")
	gamma.create("Plan delivery")
	require(alpha.workspace != beta.workspace, "duplicate names shared a workspace")
	// Hold the UI while another MCP session owns the API, then expand into E2E.
	var web struct {
		Data struct {
			ID    string
			Edits map[string]string
		}
	}
	must(json.Unmarshal([]byte(alpha.call("worktree_create", `{"repository":"web"}`)), &web))
	fmt.Println(alpha.call("web_start_staging"))
	require(strings.Contains(alpha.call("web_status"), "staging"), "wrong staging target")
	fmt.Println(alpha.call("web_test"))
	fmt.Println(alpha.call("web_start_local"))
	require(strings.Contains(alpha.call("web_status"), "local"), "wrong local target")
	fmt.Println(alpha.call("web_test"))
	require(docker("ps", "-q", "--filter", "label=io.localdev.workspace="+web.Data.ID) == "", "web started a container")
	fmt.Println(alpha.call("notifications_start"))
	reservation := operation(beta.call("session_acquire", `{"async":true,"services":["api"]}`))
	require(reservation.Status == "queued", "expected asynchronous reservation")
	acquire := fmt.Sprintf(`{"operationId":%q}`, reservation.ID)
	for limit := time.Now().Add(10 * time.Second); ; {
		result := operation(beta.call("operation_status", acquire))
		if result.Status == "ready" {
			break
		}
		require(result.Status == "queued" && time.Now().Before(limit), "reservation never became ready")
		time.Sleep(100 * time.Millisecond)
	}
	require(docker("ps", "-aq", "--filter", "label=io.localdev.workspace="+beta.workspace) == "", "reservation started a container")
	fmt.Println(beta.call("api_start"))
	require(operation(beta.call("operation_status", acquire)).Status == "succeeded", "start did not claim reservation")
	fmt.Println("Reservation stayed idle until api_start", reservation.ID)
	fmt.Println(alpha.call("dataproc_unit_test"))
	var status struct {
		Data struct {
			Sessions map[string]session
			Running  map[string]map[string]struct{ Running bool }
		}
	}
	must(json.Unmarshal([]byte(alpha.call("workspace_status")), &status))
	require(len(status.Data.Sessions) == 2 && status.Data.Running == nil, "expected recorded ownership without live probes")
	must(json.Unmarshal([]byte(alpha.call("workspace_status", `{"refresh":true}`)), &status))
	for _, s := range status.Data.Sessions {
		require(s.Lease == "", "MCP exposed a lease")
	}
	require(len(status.Data.Sessions) == 2 && status.Data.Running[web.Data.ID]["web"].Running, "missing simultaneous web and API owners")
	for id := range status.Data.Sessions {
		if id != web.Data.ID {
			require(status.Data.Running[id]["api"].Running, "API not running")
			verifyNetworkBoundary(stack(web.Data.ID), stack(id))
		}
	}
	client := http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{}}
	resp, err := client.Get("http://127.0.0.1:18430/api/customers")
	must(err)
	must(resp.Body.Close())
	require(resp.StatusCode == http.StatusConflict, "web was able to read a different workspace’s API")
	fmt.Println("Independent web and API sessions running. Cross-workspace request rejected.")
	beta.call("session_continue")
	cancelled := alpha.checkCancellation(&beta)
	queued := operation(alpha.call("e2e", backendSelection))
	require(queued.Status == "queued" && slices.Equal(queued.BlockedBy, []string{beta.workspace}), "missing asynchronous API blocker")
	query := fmt.Sprintf(`{"operationId":%q}`, queued.ID)
	alpha.resume(web.Data.Edits["web"])
	pending := operation(alpha.call("queue_status", query))
	require(pending.ID == queued.ID && pending.Workspace == alpha.workspace && pending.Status == "queued" && slices.Equal(pending.BlockedBy, queued.BlockedBy), "lost queued E2E after reconnect")
	fmt.Println("E2E still queued behind the API owner after reconnect", queued.ID)
	fmt.Println(beta.call("api_stop"))
	for limit := time.Now().Add(3 * time.Minute); ; {
		op := operation(alpha.call("operation_status", query))
		require(op.ID == queued.ID && op.Workspace == alpha.workspace, "operation identity changed on handoff")
		if op.Status == "succeeded" {
			require(op.Output != "", "missing E2E output")
			fmt.Println(op.Output)
			break
		}
		require(time.Now().Before(limit) && slices.Contains([]string{"queued", "starting", "running"}, op.Status), "asynchronous E2E "+op.Status+": "+op.Error)
		time.Sleep(500 * time.Millisecond)
	}
	beta.reject("api_stop", map[string]any{"workspace": beta.workspace})
	if os.Getenv("LOCALDEV_CHROMIUM") != "" {
		fmt.Println(run("bun", "--no-install", path("browser", "check.mjs")))
	}
	require(strings.Contains(alpha.call("web_logs"), "VITE"), "missing Vite logs")
	fmt.Println(alpha.call("web_stop"))
	require(strings.Contains(alpha.call("api_status"), `"Running":true`), "web stop affected the API")
	fmt.Println(alpha.call("session_release"))
	alpha.call("workspace_detach")
	alpha.reject("operation_status", map[string]any{"operationId": queued.ID})
	alpha.resume(web.Data.Edits["web"])
	require(operation(alpha.call("operation_status", query)).Status == "succeeded", "lost result after explicit detach")
	fmt.Println("Completed E2E result recovered after detach", queued.ID)
	for _, c := range []*evalClient{&gamma, &beta} {
		var w struct {
			Data struct {
				ID    string
				Edits map[string]string
			}
		}
		for _, key := range keysForSmoke(c == &beta) {
			result := c.call("worktree_create", fmt.Sprintf(`{"repository":%q}`, key))
			must(json.Unmarshal([]byte(result), &w))
			require(read(filepath.Join(w.Data.Edits[key], settingsPath[key])) == fixture(key, "environment"), "missing worktree environment "+key)
		}
		s := stack(w.Data.ID)
		fmt.Println(c.workspace, "environment hooks verified", len(w.Data.Edits))
		fmt.Println(c.call("dataproc_unit_test"))
		fmt.Println(c.call("api_start"))
		names := strings.Fields(docker("ps", "--filter", "label=io.localdev.workspace="+string(s), "--format", "{{.Names}}"))
		require(len(names) == 6 && slices.Contains(names, s.container("api")) && slices.Contains(names, s.container("api-postgres")) && slices.Contains(names, s.container("reports-db")), "expected API, Postgres pair, two consumers and SQS")
		fmt.Println(c.call("e2e", allSelection))
		fmt.Println(c.call("inbox"))
		fmt.Println(c.call("batch_count"))
		s.checkVolumes()
		require(s.reports("SELECT count(*) FROM results;") == "1", "reports must contain only this workspace job")
		require(s.cache("notifications", "GET", "baseline") == strings.TrimSpace(fixture("notifications", "cache.txt")) && s.cache("notifications", "PUBSUB", "NUMSUB", "notification") == "notification\n1", "notification seed missing or deliveries leaked")
		require(s.query("dataproc", "SELECT count(*) FROM batches;") == "2", "batch data leaked")
		fmt.Println(c.call("session_release"))
	}
	original.checkMain()
	alpha.call("daemon_stop")
	alpha.resume(web.Data.Edits["web"])
	recovered := operation(alpha.call("operation_status", query))
	require(recovered.Workspace == alpha.workspace && recovered.ID == queued.ID && recovered.Status == "succeeded" && recovered.Output != "", "lost completed result across daemon restart")
	fmt.Println("Named workspace and E2E result recovered after daemon restart", queued.ID)
	return map[string]string{"reservation": reservation.ID, "cancelled": cancelled, "e2e": queued.ID}
}

func keysForSmoke(workerOnly bool) []string {
	if workerOnly {
		return []string{"dataproc"}
	}
	return []string{"api", "web", "ai", "algo", "dataproc", "events", "notifications", "planning"}
}
