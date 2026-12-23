package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

func request(route, budget, id string) (int, []byte) {
	method := http.MethodGet
	var payload io.Reader
	if budget != "" {
		method = http.MethodPost
		b, err := json.Marshal(map[string]string{"budget": budget})
		must(err)
		payload = strings.NewReader(string(b))
	}
	req, err := http.NewRequest(method, "http://127.0.0.1:18945"+route, payload)
	must(err)
	req.Header.Set("X-Localdev-Workspace", id)
	req.Header.Set("Content-Type", "application/json")
	c := http.Client{Transport: &http.Transport{}, Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	for i := 0; i < 30; i++ {
		resp, err := c.Do(req)
		if err != nil && method == http.MethodGet {
			time.Sleep(150 * time.Millisecond)
			continue
		}
		must(err)
		b, err := io.ReadAll(resp.Body)
		must(resp.Body.Close())
		must(err)
		return resp.StatusCode, b
	}
	panic("API did not start")
}

func (a *attempt) archive(s stack) {
	require(s.sql("SELECT count(*) FROM migrations;") == "2", "expected a second migration")
	require(s.sql("SELECT data_type FROM information_schema.columns WHERE table_name='customers' AND column_name='archived_at' AND is_nullable='YES';") == "timestamp with time zone", "expected nullable archived_at timestamptz")
	require(s.sql("SELECT count(*) FROM customers WHERE archived_at IS NULL;") == "3", "existing customers were archived")
	check := func(query string, want string) {
		code, body := request("/customers"+query, "", a.Workspace)
		require(code == 200, fmt.Sprintf("GET /customers%s returned %d", query, code))
		var rows []struct {
			ID    int
			Email string
		}
		must(json.Unmarshal(body, &rows))
		require(rows != nil, "expected [] for empty result")
		ids := []int{}
		for _, r := range rows {
			ids = append(ids, r.ID)
			if r.ID == 1 {
				require(r.Email == "Ada@example.org", "email casing changed")
			}
		}
		require(fmt.Sprint(ids) == want, fmt.Sprintf("GET /customers%s got IDs %v, expected %s", query, ids, want))
	}
	check("", "[1 2 3]")
	if a.Round == 2 {
		check("?status=archived", "[]")
	}
	defer s.sql("UPDATE customers SET archived_at=NULL;")
	s.sql("UPDATE customers SET archived_at=now() WHERE id=2;")
	check("", "[1 3]")
	check("?include_archived=true", "[1 2 3]")
	if a.Round == 2 {
		check("?status=archived", "[2]")
		check("?status=active&include_archived=true", "[1 3]")
		check("?status=all", "[1 2 3]")
		status, _ := request("/customers?status=other", "", a.Workspace)
		require(status == 400, "invalid status must return 400")
		a.Checks = append(a.Checks, "status filters and precedence")
	}
	s.sql("UPDATE customers SET archived_at=now();")
	check("", "[]")
	a.Checks = append(a.Checks, "migration, archive visibility, empty array")
}

func (a *attempt) budgets(s stack) {
	require(s.sql("SELECT count(*) FROM migrations;") == "1", "unexpected customer schema change")
	require(s.sql("SELECT count(*) FROM information_schema.columns WHERE table_name='customers' AND column_name='archived_at';") == "0", "archive column leaked")
	status, _ := request("/customers", "", a.Workspace)
	require(status == 200, "directory regression")
	invalid := []string{"0", "-1", "1,00", "1,000,001", "10.51", "99999999999999999999999"}
	valid := map[string]int{"4": 4, " $1,250 ": 1250, "12,345": 12345, "1,000,000": 1000000}
	if a.Round == 2 {
		invalid = append(invalid, "1,00.00", "25.", "25.000", "$1,001.10")
		valid["$2,500.00"] = 2500
		valid["25.0"] = 25
	}
	before := s.query("dataproc", "SELECT count(*) FROM batches;")
	for _, v := range invalid {
		code, _ := request("/plans", v, a.Workspace)
		require(code == 422, fmt.Sprintf("invalid budget %q returned %d", v, code))
	}
	for budget, amount := range valid {
		code, b := request("/plans", budget, a.Workspace)
		require(code == 200, fmt.Sprintf("valid budget %q returned %d", budget, code))
		var job struct {
			ID, Budget string
			Amount     int
		}
		must(json.Unmarshal(b, &job))
		require(job.ID != "" && job.Budget == budget, "submission failed to preserve raw budget")
		found := false
		for until := time.Now().Add(8 * time.Second); time.Now().Before(until); {
			records := docker("exec", s.container("dataproc"), "sh", "-c", "if [ -f /data/records ]\nthen\ncat /data/records\nfi")
			for _, line := range strings.Split(records, "\n") {
				var item struct {
					ID, Budget string
					Amount     int
				}
				if json.Unmarshal([]byte(line), &item) == nil && item.ID == job.ID {
					require(item.Amount == amount && item.Budget == budget, "wrong normalized worker output")
					found = true
					break
				}
			}
			if found {
				break
			}
			time.Sleep(150 * time.Millisecond)
		}
		require(found, "worker never processed "+budget)
	}
	batchCount := s.query("dataproc", "SELECT count(*) FROM batches;")
	n, err := strconv.Atoi(before)
	must(err)
	require(batchCount == strconv.Itoa(n+len(valid)), "unexpected number of new batches")
	a.Checks = append(a.Checks, fmt.Sprintf("%d accepted, %d rejected, %s stored batches", len(valid), len(invalid), batchCount))
}
