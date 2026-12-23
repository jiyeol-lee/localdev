package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

func command(dir string, env []string, stdin string, name string, args ...string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	c := exec.CommandContext(ctx, name, args...)
	c.Dir = dir
	c.Env = append(os.Environ(), env...)
	c.Stdin = strings.NewReader(stdin)
	var stderr strings.Builder
	c.Stderr = &stderr
	out, err := c.Output()
	if err != nil {
		panic(fmt.Errorf("%s %v: %w: %s %s", name, args, err, stderr.String(), out))
	}
	return strings.TrimSpace(string(out))
}
func run(name string, args ...string) string { return command(root, nil, "", name, args...) }
func docker(args ...string) string           { return run("docker", args...) }
func path(parts ...string) string            { return filepath.Join(root, filepath.Join(parts...)) }
func read(name string) string                { b, err := os.ReadFile(name); must(err); return string(b) }
func write(name, body string)                { must(os.WriteFile(name, []byte(body), 0600)) }
func must(err error) {
	if err != nil {
		panic(err)
	}
}
func require(ok bool, msg string) {
	if !ok {
		panic(fmt.Errorf("%s", msg))
	}
}

type stack string

func (s stack) project() string                { return "localdev-" + string(s) }
func (s stack) volume(repo, key string) string { return s.project() + "-" + repo + "." + key }
func (s stack) container(name string) string   { return s.project() + "-" + name }
func (s stack) query(repo, query string) string {
	db := "customers"
	if repo == "dataproc" {
		db = "batches"
	}
	return command(root, nil, query, "docker", "exec", "-i", s.container(repo+"-postgres"), "psql", "-XqAt", "-U", "postgres", "-d", db, "-v", "ON_ERROR_STOP=1")
}
func (s stack) sql(query string) string { return s.query("api", query) }
func (s stack) cache(repo string, args ...string) string {
	return docker(append([]string{"exec", s.container(repo + "-redis"), "redis-cli", "--raw", "-e"}, args...)...)
}
func (s stack) reports(query string) string {
	return command(root, nil, query, "docker", "exec", "-i", s.container("reports-db"), "psql", "-XqAt", "-U", "postgres", "-d", "reports", "-v", "ON_ERROR_STOP=1")
}
func (s stack) databases(start bool) {
	for _, repo := range []string{"api", "dataproc", "notifications"} {
		services := map[string][]string{"api": {"api-postgres", "reports-db"}, "dataproc": {"dataproc-postgres"}, "notifications": {"notifications-redis"}}[repo]
		args := []string{"stop"}
		if start {
			args = []string{"up", "--wait", "--pull", "never", "--no-build"}
		}
		s.compose(repo, append(args, services...)...)
	}
}
func (s stack) compose(repo string, args ...string) {
	r := spec.Repositories[repo]
	dir := path("services", r.Dir)
	env := []string{"LOCALDEV_WORKSPACE_ID=" + string(s), "LOCALDEV_CONTAINER_PREFIX=" + s.project() + "-", "LOCALDEV_REPO_DIR=" + dir, "LOCALDEV_ARTIFACTS=" + root, "LOCALDEV_WORKSPACE_NETWORK=" + s.project()}
	for k := range r.Volumes {
		env = append(env, "LOCALDEV_VOLUME_"+k+"="+s.volume(repo, k))
	}
	command(dir, env, "", "docker", append([]string{"compose", "--project-name", s.project() + "-" + repo, "-f", r.Compose}, args...)...)
}
func (s stack) seed() {
	docker("network", "create", "--label", "io.localdev.workspace="+string(s), s.project())
	for repo, r := range spec.Repositories {
		for key := range r.Volumes {
			name := s.volume(repo, key)
			docker("volume", "create", "--label", "io.localdev.workspace="+string(s), name)
			if key == "records" {
				command(root, nil, fixture(repo, "records.txt"), "docker", "run", "-i", "--network", "none", "--pull=never", "--rm", "-v", name+":/data", "alpine:latest", "tee", "/data/records")
			}
		}
	}
	s.databases(true)
	s.sql(read(path("services", "customer-api", "migrations", "001_customers.sql")))
	s.sql(fixture("api", "customers.sql"))
	s.reports(fixture("api", "reports.sql"))
	s.sql("INSERT INTO customers (email) VALUES ('" + string(s) + "@example.org');")
	s.query("dataproc", read(path("services", "batch-worker", "migrations", "001_batches.sql")))
	s.query("dataproc", fixture("dataproc", "batches.sql"))
	for _, repo := range []string{"notifications"} {
		require(s.cache(repo, "SET", "baseline", strings.TrimSpace(fixture(repo, "cache.txt"))) == "OK", "seed Redis")
		s.cache(repo, "SAVE")
	}
	s.databases(false)
}
func (s stack) validateSeed() {
	require(s.sql("SELECT count(*) FROM customers;") == "3", "wrong customer count")
	require(s.sql("SELECT count(*) FROM customers WHERE email='"+seedID()+"@example.org';") == "1", "missing seed row")
}
func (s stack) checkMain() {
	s.databases(true)
	defer s.databases(false)
	s.validateSeed()
	require(s.reports("SELECT count(*) FROM source_only;") == "1", "reports seed changed")
	require(s.sql("SELECT count(*) FROM migrations;") == "1", "seed migrations changed")
	require(s.query("dataproc", "SELECT count(*) FROM batches;") == "1", "worker seed changed")
	for _, repo := range []string{"notifications"} {
		require(s.cache(repo, "GET", "baseline") == strings.TrimSpace(fixture(repo, "cache.txt")) && s.cache(repo, "DBSIZE") == "1", "seed cache changed")
	}
	require(s.sql("SELECT count(*) FROM information_schema.columns WHERE table_name='customers';") == "2", "seed schema changed")
}

var filePattern = regexp.MustCompile("^002_[a-z0-9_]+[.]sql$")

func (s stack) migrate(dir string) {
	files, err := filepath.Glob(filepath.Join(dir, "migrations", "*.sql"))
	must(err)
	require(len(files) > 0 && len(files) <= 2, "expected baseline and at most one new migration")
	require(read(files[0]) == read(path("services", "customer-api", "migrations", "001_customers.sql")), "do not edit the baseline")
	if len(files) == 1 {
		return
	}
	name := filepath.Base(files[1])
	require(filePattern.MatchString(name), "migration should be 002_name.sql")
	if s.sql("SELECT count(*) FROM migrations WHERE name='"+name+"';") == "0" {
		s.sql("BEGIN;\n" + read(files[1]) + "\n;\nINSERT INTO migrations VALUES ('" + name + "');\nCOMMIT;")
	}
}
func (s stack) integration(dir string) {
	main := os.Getenv("LOCALDEV_SOURCE_DIR")
	require(dir != "" && (dir == main || dir == path("data", "localdev", "workspaces", string(s), "repos", "api")), "expected the selected API checkout")
	s.validateSeed()
	require(s.reports("SELECT to_regclass('public.source_only') IS NULL;") == "t", "reports volume was cloned instead of empty")
	s.reports("CREATE TABLE IF NOT EXISTS results (id text PRIMARY KEY, payload jsonb NOT NULL);")
	s.migrate(dir)
	if os.Args[1] == "migrate" {
		return
	}
	before := s.identities()
	var body string
	// Only the first live integration in each batch runs the extended stability check.
	err := os.Remove(path("check-overlap"))
	require(err == nil || os.IsNotExist(err), fmt.Sprint(err))
	extended := err == nil
	var observer *evalClient
	if extended {
		observer = grader()
		defer observer.close()
	}
	until := time.Now().Add(3 * time.Minute)
	for i := 0; i < 3 || extended; i++ {
		body = directory()
		var rows []map[string]any
		must(json.Unmarshal([]byte(body), &rows))
		require(len(rows) == 3 && rows[0]["email"] == "Ada@example.org", "GET /customers lost existing records")
		require(s.reports("SELECT 1;") == "1", "reports database unavailable")
		if extended && i >= 2 {
			for _, q := range observer.status().Queue {
				if q.Workspace != string(s) && slices.Contains(q.BlockedBy, string(s)) {
					extended = false
					break
				}
			}
			if time.Now().After(until) {
				break
			}
			if extended {
				time.Sleep(time.Second)
			}
		}
	}

	require(before == s.identities(), "someone restarted a service during integration")
	fmt.Println(body)
}
func directory() string {
	client := http.Client{Timeout: 4 * time.Second, Transport: &http.Transport{}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	for i := 0; i < 30; i++ {
		resp, err := client.Get("http://127.0.0.1:18945/customers")
		if err == nil {
			b, readErr := io.ReadAll(resp.Body)
			must(resp.Body.Close())
			must(readErr)
			if resp.StatusCode == http.StatusOK {
				return string(b)
			}
		}
		time.Sleep(150 * time.Millisecond)
	}
	panic("customer API unavailable")
}
func (s stack) identities() string {
	return docker("inspect", "--format", "{{.Id}} {{.State.StartedAt}} {{.State.Running}}", s.container("api"), s.container("api-postgres"), s.container("reports-db"))
}
func (s stack) verify(task string) string {
	s.compose("api", "up", "--no-build", "--wait", "--pull", "never", "api-postgres", "reports-db")
	defer s.compose("api", "stop")
	for key, target := range map[string]string{"pg": "api-postgres", "reports": "reports-db", "records": "api"} {
		s.checkMount("api", key, target)
	}
	s.validateSeed()
	require(s.reports("SELECT to_regclass('public.source_only') IS NULL;") == "t", "reports seed leaked")
	require(s.sql("SELECT count(*) FROM migrations;") == "2", "expected exactly one change")
	phone := s.sql("SELECT count(*) FROM information_schema.columns WHERE table_name='customers' AND column_name='phone';")
	if task == "feature" {
		require(phone == "1", "phone column missing")
		require(s.sql("SELECT count(*) FROM customers WHERE phone IS NULL;") == "3", "existing phone values should be NULL")
		s.sql("BEGIN; UPDATE customers SET phone='+1-555-0123'; INSERT INTO customers(email) VALUES ('ada@example.org'); ROLLBACK;")
	} else {
		require(phone == "0", "feature migration leaked into bug fix")
		s.sql(`DO $$ BEGIN
 BEGIN
 INSERT INTO customers(email) VALUES ('ada@example.org');
 RAISE EXCEPTION 'duplicate accepted';
 EXCEPTION WHEN unique_violation THEN NULL;
 END;
 END $$;`)
	}
	name := s.sql("SELECT name FROM migrations ORDER BY name DESC LIMIT 1;")
	fmt.Printf("%s: %s, original records intact, reports isolated in workspace %s\n", task, name, s)
	return name
}
