package events

import (
	"context"
	"errors"
	"github.com/jiyeol-lee/localdev/evals/internal/lab"
	"net/http"
	"os"
)

func Process(ctx context.Context, job *lab.Job) error {
	if job.Plan == "" {
		return errors.New("missing plan identifier")
	}
	job.Event = "plan.created/" + job.Plan
	_, err := lab.Request(ctx, http.MethodPut, os.Getenv("API_BASE_URL")+"/internal/v1/core/event-type/plan/event-log/"+job.ID, *job)
	return err
}
