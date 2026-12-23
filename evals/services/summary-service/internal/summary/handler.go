package summary

import (
	"context"
	"errors"
	"fmt"
	"github.com/jiyeol-lee/localdev/evals/internal/lab"
	"net/http"
)

func Process(_ context.Context, job *lab.Job) error {
	if job.Plan == "" {
		return errors.New("plan required")
	}
	job.Summary = fmt.Sprintf("Local forecast for %s with budget %d", job.Plan, job.Amount)
	return nil
}

func Register(mux *http.ServeMux) {
	lab.Handle(mux, "POST /summary", func(ctx context.Context, j *lab.Job) error { return lab.Send(ctx, "ai", *j) })
}
