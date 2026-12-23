package planning

import (
	"context"
	"errors"
	"fmt"
	"github.com/jiyeol-lee/localdev/evals/internal/lab"
	"net/http"
)

func plan(_ context.Context, job *lab.Job) error {
	if job.Score <= 0 {
		return errors.New("score required")
	}
	job.Plan = fmt.Sprintf("plan-%02d", job.Score)
	return nil
}

func Register(mux *http.ServeMux) {
	lab.Handle(mux, "POST /pre-processing-aggregation", plan)
}
