package directory

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/jiyeol-lee/localdev/evals/internal/lab"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"time"
)

func submit(ctx context.Context, j *lab.Job) error {
	if strings.TrimSpace(j.Budget) == "" {
		return errors.New("missing budget")
	}
	*j = lab.Job{ID: rand.Text(), Budget: j.Budget, Client: 1, User: 1, Scope: "user"}
	return lab.Send(ctx, "dataproc", *j)
}
func Forward(_ context.Context, j *lab.Job) error {
	if j.Amount < 1 {
		return errors.New("missing normalized amount")
	}
	return nil
}
func Plan(ctx context.Context, j *lab.Job) error {
	plan, err := lab.Post(ctx, os.Getenv("PLANNING_URL")+"/pre-processing-aggregation", *j)
	if err != nil {
		return err
	}
	*j = plan
	_, err = lab.Post(ctx, os.Getenv("AI_HOSTNAME")+"/summary", plan)
	return err
}

func complete(ctx context.Context, j *lab.Job) error {
	b, err := json.Marshal(j)
	if err != nil {
		return err
	}
	query := `INSERT INTO results (id, payload)
 VALUES (:'id', :'payload'::jsonb)
 ON CONFLICT (id) DO NOTHING;`
	cmd := exec.CommandContext(ctx, "psql", "-Xq", "-v", "ON_ERROR_STOP=1", "-h", "reports-db", "-d", "reports", "-v", "id="+j.ID, "-v", "payload="+string(b))
	cmd.Stdin = strings.NewReader(query)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("report: %w: %s", err, out)
	}
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", os.Getenv("REDIS_ADDR"))
	if err != nil {
		return err
	}
	defer func() {
		if err := conn.Close(); err != nil {
			log.Printf("Redis close: %v", err)
		}
	}()
	if err = conn.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
		return err
	}
	if _, err = fmt.Fprintf(conn, "*3\r\n$7\r\nPUBLISH\r\n$12\r\nnotification\r\n$%d\r\n%s\r\n", len(b), b); err != nil {
		return err
	}
	reply, err := bufio.NewReader(conn).ReadString('\n')
	if err != nil {
		return err
	}
	if !strings.HasPrefix(reply, ":") || reply == ":0\r\n" {
		return fmt.Errorf("notification subscriber unavailable: %s", reply)
	}
	return nil
}

func Register(mux *http.ServeMux) {
	customers(mux)
	lab.Handle(mux, "POST /plans", submit)
	lab.Handle(mux, "PUT /internal/v1/core/event-type/plan/event-log/{id}", complete)
}
